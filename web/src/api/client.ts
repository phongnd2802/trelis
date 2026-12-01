import type {
  AnswerMode,
  Chunk,
  Citation,
  Conversation,
  ConversationCreated,
  DocumentAccessList,
  DocumentRow,
  IngestEvent,
  IngestEventType,
  LayoutEntry,
  MCPServer,
  MCPServerConnectResult,
  MCPServerCreate,
  MCPServerTestRequest,
  MCPServerTestResult,
  MCPServerUpdate,
  Principal,
  ProgressEvent,
  ResolvedToolApproval,
  RetrievalConfig,
  ToolApprovalDecision,
  ToolApprovalEvent,
  ToolApprovalResolvedEvent,
  ToolCallEvent,
  ToolResultEvent,
} from '../types';
import { SSEParser, type SSEEvent } from './sse';

/**
 * ApiError is a failed API request with a user-facing message and its HTTP
 * status.
 */
export class ApiError extends Error {
  /** status is the HTTP status code of the failed response. */
  readonly status: number;

  constructor(message: string, status: number) {
    super(message);
    this.name = 'ApiError';
    this.status = status;
  }
}

/**
 * UnauthorizedError is a 401: the API key is missing, invalid, or revoked.
 * The app signs out and returns to the key screen when it sees one.
 */
export class UnauthorizedError extends ApiError {
  constructor(message: string) {
    super(message, 401);
    this.name = 'UnauthorizedError';
  }
}

/**
 * DuplicateDocumentError is a 409 from an upload: the caller already uploaded
 * the same content, and document is that earlier Document.
 */
export class DuplicateDocumentError extends ApiError {
  /** document is the earlier Document with the same content. */
  readonly document: DocumentRow;

  constructor(message: string, document: DocumentRow) {
    super(message, 409);
    this.name = 'DuplicateDocumentError';
    this.document = document;
  }
}

/** Reports whether error is a 409 duplicate upload. */
export function isDuplicateDocument(error: unknown): error is DuplicateDocumentError {
  return error instanceof DuplicateDocumentError;
}

/** Reports whether error is a 401 from the API. */
export function isUnauthorized(error: unknown): boolean {
  return error instanceof UnauthorizedError;
}

/** Reports whether error is a 404 from the API. */
export function isNotFound(error: unknown): boolean {
  return error instanceof ApiError && error.status === 404;
}

/**
 * Reports whether error is the 404 for a Document whose parsed Markdown was
 * never stored, because it was ingested before Markdown was kept.
 */
export function isMarkdownNotStored(error: unknown): boolean {
  return (
    error instanceof ApiError &&
    error.status === 404 &&
    error.message === 'markdown not stored'
  );
}

/**
 * Reports whether error is the 404 for a Document whose layout map was never
 * stored, because it was parsed from the Source File's own text.
 */
export function isLayoutNotStored(error: unknown): boolean {
  return (
    error instanceof ApiError &&
    error.status === 404 &&
    error.message === 'layout not stored'
  );
}

/** Reports whether error is a 409 from the API. */
export function isConflict(error: unknown): boolean {
  return error instanceof ApiError && error.status === 409;
}

/** Reports whether error is an AbortError from a stopped request. */
export function isAbortError(error: unknown): boolean {
  return (
    typeof error === 'object' &&
    error !== null &&
    'name' in error &&
    (error as { name?: unknown }).name === 'AbortError'
  );
}

/**
 * Returns the user-facing message to show for error. A list load shows this;
 * a user action that reports next to a control uses describeInlineError,
 * which withholds a 500's internal message.
 */
export function describeError(error: unknown): string {
  if (error instanceof ApiError) return error.message;
  if (error instanceof Error && error.message) return error.message;
  return 'Something went wrong.';
}

/**
 * Returns the API's client-safe message for a 400, 409 or 502, and a generic
 * message for every other failure.
 */
export function describeInlineError(error: unknown): string {
  if (
    error instanceof ApiError &&
    (error.status === 400 || error.status === 409 || error.status === 502)
  ) {
    return error.message;
  }
  return 'Something went wrong. Please try again.';
}

function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === 'object' && value !== null;
}

async function readBody(response: Response): Promise<unknown> {
  let text = '';
  try {
    text = await response.text();
  } catch {
    return undefined;
  }
  if (!text) return undefined;
  try {
    return JSON.parse(text);
  } catch {
    return undefined;
  }
}

function messageFromBody(body: unknown, status: number): string {
  if (isRecord(body)) {
    const error = body.error;
    if (typeof error === 'string' && error.trim() !== '') return error;
    if (isRecord(error) && typeof error.message === 'string' && error.message.trim() !== '') {
      return error.message;
    }
  }
  return `Request failed with status ${status}`;
}

function errorFromBody(body: unknown, status: number): ApiError {
  const message = messageFromBody(body, status);
  if (status === 401) return new UnauthorizedError(message);
  return new ApiError(message, status);
}

async function errorFromResponse(response: Response): Promise<ApiError> {
  return errorFromBody(await readBody(response), response.status);
}

function dataFromBody<T>(body: unknown): T {
  if (isRecord(body) && body.success === true && 'data' in body) {
    return body.data as T;
  }
  if (isRecord(body) && body.success === false) {
    throw new ApiError(messageFromBody(body, 200), 200);
  }
  // GET /me answers the bare Principal rather than the envelope.
  return body as T;
}

async function getJSON<T>(path: string, key: string): Promise<T> {
  const response = await fetch(path, {
    headers: { Authorization: `Bearer ${key}` },
  });
  if (!response.ok) throw await errorFromResponse(response);
  return dataFromBody<T>(await readBody(response));
}

/** sendJSON sends one JSON body with method and reads the data envelope. */
async function sendJSON<T>(
  method: 'POST' | 'PUT',
  path: string,
  key: string,
  body: unknown,
): Promise<T> {
  const response = await fetch(path, {
    method,
    headers: {
      Authorization: `Bearer ${key}`,
      'Content-Type': 'application/json',
    },
    body: JSON.stringify(body),
  });
  if (!response.ok) throw await errorFromResponse(response);
  return dataFromBody<T>(await readBody(response));
}

/** Returns the Principal the API key belongs to, as GET /me answers it. */
export function getMe(key: string): Promise<Principal> {
  return getJSON<Principal>('/api/me', key);
}

/** Returns one readable Chunk by id, or throws a 404 ApiError. */
export function getChunk(key: string, chunkId: string): Promise<Chunk> {
  return getJSON<Chunk>(`/api/chunks/${encodeURIComponent(chunkId)}`, key);
}

/** Returns one readable Document by id, as GET /documents/{id} answers it. */
export function getDocument(key: string, documentId: string): Promise<DocumentRow> {
  return getJSON<DocumentRow>(`/api/documents/${encodeURIComponent(documentId)}`, key);
}

/** Creates a Conversation owned by the caller for a follow-up question series. */
export function createConversation(key: string): Promise<ConversationCreated> {
  return sendJSON<ConversationCreated>('POST', '/api/conversations', key, {});
}

/** Returns the caller's Conversation with its turns, or throws a 404 ApiError. */
export function getConversation(key: string, conversationId: string): Promise<Conversation> {
  return getJSON<Conversation>(
    `/api/conversations/${encodeURIComponent(conversationId)}`,
    key,
  );
}

/**
 * Answers one pending Tool Approval. An approval that is no longer pending or
 * has expired throws a 409 ApiError; an unknown or foreign one throws a 404.
 */
export function resolveToolApproval(
  key: string,
  approvalId: string,
  decision: ToolApprovalDecision,
  remember: boolean,
): Promise<ResolvedToolApproval> {
  return sendJSON<ResolvedToolApproval>(
    'POST',
    `/api/tool-approvals/${encodeURIComponent(approvalId)}`,
    key,
    { decision, remember },
  );
}

/** DocumentPage is one page of the Documents the caller can read. */
export interface DocumentPage {
  /** documents are the rows on this page, newest first. */
  documents: DocumentRow[];
  /** total is how many readable Documents there are in all. */
  total: number;
}

/**
 * Returns one page of the Documents the caller can read. The page envelope
 * carries the total outside data, so it is read here rather than through
 * dataFromBody.
 */
export async function listDocuments(
  key: string,
  page: number,
  pageSize: number,
): Promise<DocumentPage> {
  const response = await fetch(
    `/api/documents?page=${page}&page_size=${pageSize}`,
    { headers: { Authorization: `Bearer ${key}` } },
  );
  if (!response.ok) throw await errorFromResponse(response);

  const body = await readBody(response);
  if (isRecord(body) && body.success === true && Array.isArray(body.data)) {
    return {
      documents: body.data as DocumentRow[],
      total: typeof body.total === 'number' ? body.total : body.data.length,
    };
  }
  if (isRecord(body) && body.success === false) {
    throw new ApiError(messageFromBody(body, response.status), response.status);
  }
  throw new ApiError('Unexpected response from the API.', response.status);
}

/**
 * Uploads one Source File as a new Document with its Access List. A 409
 * duplicate throws a DuplicateDocumentError carrying the earlier Document.
 */
export async function uploadDocument(
  key: string,
  file: File,
  accessList: DocumentAccessList,
): Promise<DocumentRow> {
  const form = new FormData();
  form.append('file', file);
  form.append('principals', accessList.principals.join(','));
  form.append('groups', accessList.groups.join(','));
  form.append('everyone', accessList.everyone ? 'true' : 'false');

  const response = await fetch('/api/documents', {
    method: 'POST',
    headers: { Authorization: `Bearer ${key}` },
    body: form,
  });
  if (!response.ok) {
    const body = await readBody(response);
    if (
      response.status === 409 &&
      isRecord(body) &&
      body.code === 'duplicate_document' &&
      isRecord(body.data)
    ) {
      throw new DuplicateDocumentError(
        typeof body.message === 'string'
          ? body.message
          : 'You already uploaded this Source File.',
        body.data as unknown as DocumentRow,
      );
    }
    throw errorFromBody(body, response.status);
  }
  return dataFromBody<DocumentRow>(await readBody(response));
}

/** Deletes a Document the caller owns, or throws an ApiError. */
export async function deleteDocument(key: string, documentId: string): Promise<void> {
  const response = await fetch(`/api/documents/${encodeURIComponent(documentId)}`, {
    method: 'DELETE',
    headers: { Authorization: `Bearer ${key}` },
  });
  if (!response.ok) throw await errorFromResponse(response);
}

/**
 * Returns the bytes of one Figure of a readable Document, or throws a 404
 * ApiError. An <img src> cannot send the bearer key, so the panel fetches the
 * blob and shows it through an object URL.
 */
export async function getFigure(
  key: string,
  documentId: string,
  figureId: string,
): Promise<Blob> {
  const response = await fetch(
    `/api/documents/${encodeURIComponent(documentId)}/figures/${encodeURIComponent(figureId)}`,
    { headers: { Authorization: `Bearer ${key}` } },
  );
  if (!response.ok) throw await errorFromResponse(response);
  return response.blob();
}

/**
 * Returns the bytes of one readable Document's Source File, or throws a 404
 * ApiError. The preview sheet and its Download action read the originals
 * through this, never through a bucket URL, which cannot send the bearer key.
 */
export async function getDocumentFile(
  key: string,
  documentId: string,
): Promise<Blob> {
  const response = await fetch(
    `/api/documents/${encodeURIComponent(documentId)}/file`,
    { headers: { Authorization: `Bearer ${key}` } },
  );
  if (!response.ok) throw await errorFromResponse(response);
  return response.blob();
}

/**
 * Returns the parsed Markdown of one readable Document, or throws a 404
 * ApiError: "markdown not stored" when it was ingested before Markdown was
 * kept. The preview sheet renders it and finds a Chunk's offsets in it.
 */
export async function getDocumentMarkdown(
  key: string,
  documentId: string,
): Promise<string> {
  const response = await fetch(
    `/api/documents/${encodeURIComponent(documentId)}/markdown`,
    { headers: { Authorization: `Bearer ${key}` } },
  );
  if (!response.ok) throw await errorFromResponse(response);
  return response.text();
}

/**
 * Returns the layout map of one readable Document, or null when it has none:
 * a Document parsed from the Source File's own text answers 404 "layout not
 * stored", which is not an error. The preview draws a Chunk's boxes from it.
 */
export async function getDocumentLayout(
  key: string,
  documentId: string,
): Promise<LayoutEntry[] | null> {
  const response = await fetch(
    `/api/documents/${encodeURIComponent(documentId)}/layout`,
    { headers: { Authorization: `Bearer ${key}` } },
  );
  if (response.status === 404) {
    const error = await errorFromResponse(response);
    if (isLayoutNotStored(error)) return null;
    throw error;
  }
  if (!response.ok) throw await errorFromResponse(response);
  return (await response.json()) as LayoutEntry[];
}

/** AnswerOptions asks an answer to continue a Conversation with a Retrieval Config. */
export interface AnswerOptions {
  /** conversationId carries the Conversation's history and records the turn. */
  conversationId?: string;
  /** retrievalConfig names the Retrieval Techniques the answer runs. */
  retrievalConfig?: RetrievalConfig;
  /** Selects an Agent Answer; the Pipeline Answer when omitted. */
  mode?: AnswerMode;
  /** signal aborts the answer request. */
  signal?: AbortSignal;
}

/** AnswerHandlers receives the Answer Events of one streamed answer. */
export interface AnswerHandlers {
  /** onProgress receives one step of the answer as it starts, ends or fails. */
  onProgress?: (event: ProgressEvent) => void;
  /** onToolCall receives one tool call as it starts. */
  onToolCall?: (call: ToolCallEvent) => void;
  /** onToolApproval receives one External Tool call waiting for an approval. */
  onToolApproval?: (approval: ToolApprovalEvent) => void;
  /** onToolApprovalResolved receives the final status of one Tool Approval. */
  onToolApprovalResolved?: (resolved: ToolApprovalResolvedEvent) => void;
  /** onToolResult receives one tool call's sources or error as it ends. */
  onToolResult?: (result: ToolResultEvent) => void;
  /** onToken receives one raw model delta to append to the answer. */
  onToken?: (text: string) => void;
  /** onCitation receives one source the finished answer cites. */
  onCitation?: (citation: Citation) => void;
  /** onDone receives the cleaned answer and its finish reason. */
  onDone?: (answer: string, finishReason: string) => void;
  /** onError receives the terminal error message; the stream then ends. */
  onError?: (message: string) => void;
}

function citationFrom(value: unknown): Citation | undefined {
  if (!isRecord(value)) return undefined;
  const { marker, chunk_id, document_id } = value;
  if (
    typeof marker !== 'number' ||
    typeof chunk_id !== 'string' ||
    typeof document_id !== 'string'
  ) {
    return undefined;
  }
  return { marker, chunk_id, document_id };
}

function progressFrom(value: unknown): ProgressEvent | undefined {
  if (!isRecord(value)) return undefined;
  const { step, status, detail } = value;
  if (typeof step !== 'string') return undefined;
  if (status !== 'started' && status !== 'finished' && status !== 'failed') {
    return undefined;
  }
  return {
    step,
    status,
    detail: isRecord(detail) ? detail : undefined,
  };
}

interface ToolEventBase {
  step: number;
  call_id: string;
  tool: string;
}

/** toolEventBase parses the fields every tool event carries, or undefined. */
function toolEventBase(
  value: unknown,
): (ToolEventBase & Record<string, unknown>) | undefined {
  if (!isRecord(value)) return undefined;
  const { step, call_id, tool } = value;
  if (
    typeof step !== 'number' ||
    typeof call_id !== 'string' ||
    typeof tool !== 'string'
  ) {
    return undefined;
  }
  return value as ToolEventBase & Record<string, unknown>;
}

function toolCallFrom(value: unknown): ToolCallEvent | undefined {
  const base = toolEventBase(value);
  if (!base || !('arguments' in base)) return undefined;
  return {
    step: base.step,
    call_id: base.call_id,
    tool: base.tool,
    arguments: base.arguments,
  };
}

function toolApprovalFrom(value: unknown): ToolApprovalEvent | undefined {
  const base = toolEventBase(value);
  if (!base || !('arguments' in base)) return undefined;
  const { approval_id, expires_at } = base;
  if (
    typeof approval_id !== 'string' ||
    typeof expires_at !== 'string' ||
    Number.isNaN(Date.parse(expires_at))
  ) {
    return undefined;
  }
  return {
    approval_id,
    step: base.step,
    call_id: base.call_id,
    tool: base.tool,
    arguments: base.arguments,
    expires_at,
  };
}

function toolApprovalResolvedFrom(
  value: unknown,
): ToolApprovalResolvedEvent | undefined {
  if (!isRecord(value)) return undefined;
  const { approval_id, call_id, status } = value;
  if (
    typeof approval_id !== 'string' ||
    typeof call_id !== 'string' ||
    (status !== 'approved' && status !== 'rejected' && status !== 'expired')
  ) {
    return undefined;
  }
  return { approval_id, call_id, status };
}

function toolResultFrom(value: unknown): ToolResultEvent | undefined {
  const base = toolEventBase(value);
  if (!base) return undefined;
  const { sources, error } = base;
  if (!Array.isArray(sources)) return undefined;
  return {
    step: base.step,
    call_id: base.call_id,
    tool: base.tool,
    sources: sources
      .map(citationFrom)
      .filter((citation): citation is Citation => citation !== undefined),
    error: typeof error === 'string' ? error : undefined,
  };
}

/**
 * drainEventStream reads an SSE body until dispatch returns true or the body
 * ends, then cancels the reader. It reports whether dispatch stopped it.
 */
async function drainEventStream(
  body: ReadableStream<Uint8Array>,
  dispatch: (event: SSEEvent) => boolean,
): Promise<boolean> {
  const reader = body.getReader();
  const decoder = new TextDecoder();
  const parser = new SSEParser();
  let finished = false;

  const drain = (events: SSEEvent[]): boolean => {
    for (const event of events) {
      if (dispatch(event)) return true;
    }
    return false;
  };

  try {
    while (!finished) {
      const { done, value } = await reader.read();
      if (done) break;
      finished = drain(parser.feed(decoder.decode(value, { stream: true })));
    }

    if (!finished) finished = drain(parser.feed(decoder.decode()));
    if (!finished) finished = drain(parser.flush());
  } finally {
    try {
      await reader.cancel();
    } catch {
      // The stream is already closed or the read was aborted.
    }
  }
  return finished;
}

/**
 * streamAnswer posts a query and reads the Answer Events off the SSE
 * response. A failure before streaming starts is a JSON error and throws;
 * after that, an error event is reported to onError and ends the stream.
 */
export async function streamAnswer(
  question: string,
  key: string,
  handlers: AnswerHandlers,
  options?: AnswerOptions,
): Promise<void> {
  const body: Record<string, unknown> = { query: question, debug: false };
  if (options?.conversationId) body.conversation_id = options.conversationId;
  if (options?.retrievalConfig) body.retrieval_config = options.retrievalConfig;
  if (options?.mode === 'agent') body.mode = options.mode;

  const response = await fetch('/api/answer', {
    method: 'POST',
    headers: {
      Authorization: `Bearer ${key}`,
      'Content-Type': 'application/json',
      Accept: 'text/event-stream',
    },
    body: JSON.stringify(body),
    signal: options?.signal,
  });
  if (!response.ok) throw await errorFromResponse(response);

  const contentType = response.headers.get('content-type') ?? '';
  if (!contentType.toLowerCase().includes('text/event-stream')) {
    const message = messageFromBody(await readBody(response), response.status);
    throw new ApiError(message, response.status);
  }
  if (!response.body) throw new ApiError('The answer stream was empty.', response.status);

  const dispatch = (event: SSEEvent): boolean => {
    let payload: unknown;
    try {
      payload = JSON.parse(event.data);
    } catch {
      return false;
    }

    switch (event.event) {
      case 'tool_call': {
        const call = toolCallFrom(payload);
        if (call) handlers.onToolCall?.(call);
        break;
      }
      case 'tool_approval': {
        const approval = toolApprovalFrom(payload);
        if (approval) handlers.onToolApproval?.(approval);
        break;
      }
      case 'tool_approval_resolved': {
        const resolved = toolApprovalResolvedFrom(payload);
        if (resolved) handlers.onToolApprovalResolved?.(resolved);
        break;
      }
      case 'tool_result': {
        const result = toolResultFrom(payload);
        if (result) handlers.onToolResult?.(result);
        break;
      }
      case 'progress': {
        const progress = progressFrom(payload);
        if (progress) handlers.onProgress?.(progress);
        break;
      }
      case 'token':
        if (isRecord(payload) && typeof payload.text === 'string') {
          handlers.onToken?.(payload.text);
        }
        break;
      case 'citation': {
        const citation = citationFrom(payload);
        if (citation) handlers.onCitation?.(citation);
        break;
      }
      case 'done':
        if (isRecord(payload)) {
          handlers.onDone?.(
            typeof payload.answer === 'string' ? payload.answer : '',
            typeof payload.finish_reason === 'string' ? payload.finish_reason : '',
          );
          return true;
        }
        break;
      case 'error':
        if (isRecord(payload)) {
          handlers.onError?.(
            typeof payload.message === 'string' ? payload.message : 'The answer failed.',
          );
          return true;
        }
        break;
      default:
        break;
    }
    return false;
  };

  await drainEventStream(response.body, dispatch);
}

function ingestEventFrom(frame: SSEEvent): IngestEvent | undefined {
  let payload: unknown;
  try {
    payload = JSON.parse(frame.data);
  } catch {
    return undefined;
  }
  if (!isRecord(payload)) return undefined;

  const type = typeof payload.type === 'string' ? payload.type : frame.event;
  if (type === undefined) return undefined;
  const { document_id, upload_id, created_at } = payload;
  if (typeof document_id !== 'string' || typeof upload_id !== 'string') return undefined;

  return {
    document_id,
    upload_id,
    type: type as IngestEventType,
    detail: isRecord(payload.detail) ? payload.detail : null,
    created_at: typeof created_at === 'string' ? created_at : '',
  };
}

const INITIAL_RECONNECT_DELAY_MS = 1000;
const MAX_RECONNECT_DELAY_MS = 30_000;

/**
 * waitForReconnect resolves true after ms, or false as soon as signal aborts.
 */
function waitForReconnect(ms: number, signal?: AbortSignal): Promise<boolean> {
  if (signal?.aborted) return Promise.resolve(false);

  return new Promise((resolve) => {
    const finish = (resume: boolean) => {
      clearTimeout(timer);
      signal?.removeEventListener('abort', onAbort);
      resolve(resume);
    };
    const onAbort = () => finish(false);
    const timer = setTimeout(() => finish(true), ms);
    signal?.addEventListener('abort', onAbort, { once: true });
  });
}

/**
 * streamIngestEvents follows one Document's Ingest Events. The stream ends at
 * the current Upload's completed or failed event; when it ends before one,
 * the read reconnects after a growing wait with Last-Event-ID so no step is
 * lost.
 */
export async function streamIngestEvents(
  key: string,
  documentId: string,
  onEvent: (event: IngestEvent) => void,
  signal?: AbortSignal,
): Promise<void> {
  const path = `/api/documents/${encodeURIComponent(documentId)}/events`;
  let lastId: string | undefined;
  let reconnectDelay = INITIAL_RECONNECT_DELAY_MS;

  for (;;) {
    const headers: Record<string, string> = {
      Authorization: `Bearer ${key}`,
      Accept: 'text/event-stream',
    };
    if (lastId !== undefined) headers['Last-Event-ID'] = lastId;

    const response = await fetch(path, { headers, signal });
    if (!response.ok) throw await errorFromResponse(response);

    const contentType = response.headers.get('content-type') ?? '';
    if (!contentType.toLowerCase().includes('text/event-stream')) {
      const message = messageFromBody(await readBody(response), response.status);
      throw new ApiError(message, response.status);
    }
    if (!response.body) throw new ApiError('The ingest stream was empty.', response.status);

    const finished = await drainEventStream(response.body, (frame) => {
      if (frame.id !== undefined && frame.id !== '') lastId = frame.id;
      const event = ingestEventFrom(frame);
      if (!event) return false;
      reconnectDelay = INITIAL_RECONNECT_DELAY_MS;
      onEvent(event);
      return event.type === 'completed' || event.type === 'failed';
    });
    if (finished) return;
    if (!(await waitForReconnect(reconnectDelay, signal))) return;
    reconnectDelay = Math.min(reconnectDelay * 2, MAX_RECONNECT_DELAY_MS);
  }
}

/** Returns every MCP server: the config entries first, then the stored ones. */
export function listMcpServers(key: string): Promise<MCPServer[]> {
  return getJSON<MCPServer[]>('/api/mcp-servers', key);
}

/** Creates one stored HTTP MCP server and applies it without a restart. */
export function createMcpServer(
  key: string,
  server: MCPServerCreate,
): Promise<MCPServer> {
  return sendJSON<MCPServer>('POST', '/api/mcp-servers', key, server);
}

/** Replaces one stored MCP server's endpoint, tools, timeout and auth. */
export function updateMcpServer(
  key: string,
  name: string,
  server: MCPServerUpdate,
): Promise<MCPServer> {
  return sendJSON<MCPServer>(
    'PUT',
    `/api/mcp-servers/${encodeURIComponent(name)}`,
    key,
    server,
  );
}

/** Deletes one stored MCP server and drops its session. */
export async function deleteMcpServer(key: string, name: string): Promise<void> {
  const response = await fetch(
    `/api/mcp-servers/${encodeURIComponent(name)}`,
    {
      method: 'DELETE',
      headers: { Authorization: `Bearer ${key}` },
    },
  );
  if (!response.ok) throw await errorFromResponse(response);
}

/** Dials one endpoint and returns every tool it offers, storing nothing. */
export function testMcpServer(
  key: string,
  request: MCPServerTestRequest,
): Promise<MCPServerTestResult> {
  return sendJSON<MCPServerTestResult>(
    'POST',
    '/api/mcp-servers/test',
    key,
    request,
  );
}

/** Starts one stored OAuth server's Connect flow. */
export function connectMcpServer(
  key: string,
  name: string,
): Promise<MCPServerConnectResult> {
  return sendJSON<MCPServerConnectResult>(
    'POST',
    `/api/mcp-servers/${encodeURIComponent(name)}/oauth/connect`,
    key,
    {},
  );
}
