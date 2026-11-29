import type { Chunk, Citation, DocumentInfo, Principal } from '../types';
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

/** Reports whether error is a 401 from the API. */
export function isUnauthorized(error: unknown): boolean {
  return error instanceof UnauthorizedError;
}

/** Reports whether error is a 404 from the API. */
export function isNotFound(error: unknown): boolean {
  return error instanceof ApiError && error.status === 404;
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

/** Returns the user-facing message to show for error. */
export function describeError(error: unknown): string {
  if (error instanceof ApiError) return error.message;
  if (error instanceof Error && error.message) return error.message;
  return 'Something went wrong.';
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

async function errorFromResponse(response: Response): Promise<ApiError> {
  const message = messageFromBody(await readBody(response), response.status);
  if (response.status === 401) return new UnauthorizedError(message);
  return new ApiError(message, response.status);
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

/** Returns the Principal the API key belongs to, as GET /me answers it. */
export function getMe(key: string): Promise<Principal> {
  return getJSON<Principal>('/api/me', key);
}

/** Returns one readable Chunk by id, or throws a 404 ApiError. */
export function getChunk(key: string, chunkId: string): Promise<Chunk> {
  return getJSON<Chunk>(`/api/chunks/${encodeURIComponent(chunkId)}`, key);
}

/** Returns one readable Document's metadata by id, or throws a 404 ApiError. */
export function getDocument(key: string, documentId: string): Promise<DocumentInfo> {
  return getJSON<DocumentInfo>(`/api/documents/${encodeURIComponent(documentId)}`, key);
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

/** AnswerHandlers receives the Answer Events of one streamed Pipeline Answer. */
export interface AnswerHandlers {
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

/**
 * streamAnswer posts a query and reads the Answer Events off the SSE
 * response. A failure before streaming starts is a JSON error and throws;
 * after that, an error event is reported to onError and ends the stream.
 */
export async function streamAnswer(
  question: string,
  key: string,
  handlers: AnswerHandlers,
  signal?: AbortSignal,
): Promise<void> {
  const response = await fetch('/api/answer', {
    method: 'POST',
    headers: {
      Authorization: `Bearer ${key}`,
      'Content-Type': 'application/json',
      Accept: 'text/event-stream',
    },
    body: JSON.stringify({ query: question, debug: false }),
    signal,
  });
  if (!response.ok) throw await errorFromResponse(response);

  const contentType = response.headers.get('content-type') ?? '';
  if (!contentType.toLowerCase().includes('text/event-stream')) {
    const message = messageFromBody(await readBody(response), response.status);
    throw new ApiError(message, response.status);
  }
  if (!response.body) throw new ApiError('The answer stream was empty.', response.status);

  const reader = response.body.getReader();
  const decoder = new TextDecoder();
  const parser = new SSEParser();
  let finished = false;

  const dispatch = (event: SSEEvent): boolean => {
    let payload: unknown;
    try {
      payload = JSON.parse(event.data);
    } catch {
      return false;
    }

    switch (event.event) {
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
}
