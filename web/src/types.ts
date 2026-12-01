/** Group is a named set of Principals that access can be granted to at once. */
export interface Group {
  id: string;
  name: string;
}

/** Principal is the identity an API key authenticates as. */
export interface Principal {
  id: string;
  name: string;
  operator: boolean;
  groups: Group[];
}

/** Citation is one source an answer cites: its marker, Chunk and Document. */
export interface Citation {
  marker: number;
  chunk_id: string;
  document_id: string;
}

/** Chunk is a contiguous piece of a Document's text that can be cited. */
export interface Chunk {
  id: string;
  document_id: string;
  seq: number;
  content: string;
  context_header: string;
  /** start_offset is the Chunk's first rune in the Document's parsed text. */
  start_offset: number;
  /** end_offset is the rune after the Chunk's last one. */
  end_offset: number;
  /** pages are the Source File pages the Chunk covers, when its parser recorded them. */
  pages?: number[] | null;
}

/** DocumentInfo is the Document metadata the source panel shows. */
export interface DocumentInfo {
  id: string;
  title: string;
  file_name: string;
  file_type: string;
  /** parser names what produced the parsed Markdown: plaintext, anydoc or docling. */
  parser?: string | null;
}

/**
 * ChunkHighlight is a Chunk to mark in a Document's parsed Markdown: its rune
 * offsets into that text, its own content, and the pages it covers. A PDF
 * uses the pages and its Document's parser to choose where to look for it.
 */
export interface ChunkHighlight {
  start: number;
  end: number;
  content: string;
  /** pages are searched first in a PDF, so a Chunk is found on its own page. */
  pages?: number[] | null;
}

/** LayoutBBox is one layout entry's box on its Source File page, in PDF points. */
export interface LayoutBBox {
  l: number;
  t: number;
  r: number;
  b: number;
  /**
   * coord_origin is TOPLEFT or BOTTOMLEFT: it says whether (l, t) is measured
   * from the page's top-left or bottom-left.
   */
  coord_origin: string;
}

/** LayoutEntry is one Docling element aligned to the parsed Markdown. */
export interface LayoutEntry {
  /** start is the first rune of the parsed Markdown the entry covers. */
  start: number;
  /** end is the rune after the entry's last one. */
  end: number;
  /** page is the entry's 1-based Source File page. */
  page: number;
  /** bbox is the entry's box on that page. */
  bbox: LayoutBBox;
}

/** ParseStatus is where a Document is in its ingest. */
export type ParseStatus = 'pending' | 'processing' | 'completed' | 'failed';

/** DocumentAccessList names who can read a Document, or everyone. */
export interface DocumentAccessList {
  principals: string[];
  groups: string[];
  everyone: boolean;
}

/** DocumentRow is one Document row in the sidebar. */
export interface DocumentRow extends DocumentInfo {
  file_size: number;
  parse_status: ParseStatus;
  parse_error?: string;
  owned: boolean;
  created_at: string;
  updated_at: string;
  access_list?: DocumentAccessList;
}

/** IngestEventType names one step of a Document's ingest. */
export type IngestEventType =
  | 'parse_started'
  | 'parse_finished'
  | 'embed_batch_finished'
  | 'upload_replaced'
  | 'completed'
  | 'failed';

/** IngestEvent is one step of a Document's ingest, streamed over SSE. */
export interface IngestEvent {
  document_id: string;
  upload_id: string;
  type: IngestEventType;
  detail: Record<string, unknown> | null;
  created_at: string;
}

/** RetrievalTechnique is one way of finding evidence the server can switch on. */
export type RetrievalTechnique =
  | 'dense'
  | 'bm25'
  | 'rerank'
  | 'parent_child'
  | 'query_rewrite'
  | 'query_decomposition'
  | 'hyde';

/** RetrievalConfig is a named combination of Retrieval Techniques switched on. */
export interface RetrievalConfig {
  techniques: RetrievalTechnique[];
}

/** AnswerMode selects a Pipeline Answer or an Agent Answer. */
export type AnswerMode = 'pipeline' | 'agent';

/** ToolApprovalStatus is where one Tool Approval stands. */
export type ToolApprovalStatus = 'pending' | 'approved' | 'rejected' | 'expired';

/** ToolApprovalDecision is how a Principal answers a Tool Approval. */
export type ToolApprovalDecision = 'approve' | 'reject';

/** ToolApproval is one stored Tool Approval, as the API returns it. */
export interface ToolApproval {
  id: string;
  answer_id: string;
  conversation_id: string | null;
  call_id: string;
  tool: string;
  arguments: unknown;
  status: ToolApprovalStatus;
  remember: boolean;
  created_at: string;
  expires_at: string;
  resolved_at: string | null;
}

/** ResolvedToolApproval is a Tool Approval POST /tool-approvals/{id} settles. */
export type ResolvedToolApproval = ToolApproval & {
  status: Exclude<ToolApprovalStatus, 'pending'>;
};

/**
 * ProgressEvent is a `progress` Answer Event: one step of a streamed answer
 * as it starts, finishes or fails.
 */
export interface ProgressEvent {
  /** step is the step's fixed name, such as search or generate. */
  step: string;
  status: 'started' | 'finished' | 'failed';
  /** detail is the small metadata the step reports, never Document text. */
  detail?: Record<string, unknown>;
}

/** ToolCallEvent is one tool call of an Agent Answer as it starts. */
export interface ToolCallEvent {
  step: number;
  call_id: string;
  tool: string;
  arguments: unknown;
}

/** ToolApprovalEvent is one External Tool call waiting for a Tool Approval. */
export interface ToolApprovalEvent {
  approval_id: string;
  step: number;
  call_id: string;
  tool: string;
  arguments: unknown;
  expires_at: string;
}

/** ToolApprovalResolvedEvent is one Tool Approval the turn has settled. */
export interface ToolApprovalResolvedEvent {
  approval_id: string;
  call_id: string;
  status: Exclude<ToolApprovalStatus, 'pending'>;
}

/** ToolResultEvent is one tool call of an Agent Answer as it ends. */
export interface ToolResultEvent {
  step: number;
  call_id: string;
  tool: string;
  sources: Citation[];
  error?: string;
}

/**
 * AgentStepStatus is where one tool call of an Agent Answer stands; ended
 * means the answer settled before the call returned a result.
 */
export type AgentStepStatus = 'running' | 'done' | 'error' | 'ended';

/** ToolApprovalPrompt is the state of one Tool Approval card. */
export type ToolApprovalPrompt =
  | { kind: 'pending'; id: string; expiresAt: string; timed: boolean }
  | {
      kind: 'deciding';
      id: string;
      decision: ToolApprovalDecision;
      remember: boolean;
    }
  | {
      kind: 'failed';
      id: string;
      decision: ToolApprovalDecision;
      remember: boolean;
      message: string;
    }
  | { kind: 'settled'; id: string; status: Exclude<ToolApprovalStatus, 'pending'> }
  | { kind: 'unavailable'; id: string }
  | { kind: 'ended'; id: string; reason: 'stopped' | 'answer-ended' };

/** AgentStep is one tool call of an Agent Answer and what came of it. */
export interface AgentStep {
  step: number;
  callId: string;
  tool: string;
  arguments: unknown;
  status: AgentStepStatus;
  sources: Citation[];
  error?: string;
  approval?: ToolApprovalPrompt;
}

/** ConversationTurn is one question asked in a Conversation and its answer. */
export interface ConversationTurn {
  seq: number;
  question: string;
  rewritten_query?: string;
  answer: string;
  withheld?: boolean;
  created_at: string;
}

/** Conversation is one Principal's ordered question and answer turns. */
export interface Conversation {
  id: string;
  created_at: string;
  turns: ConversationTurn[];
}

/** ConversationCreated is the new Conversation POST /conversations returns. */
export interface ConversationCreated {
  id: string;
  created_at: string;
}

/** SourceRef names one cited Chunk: its marker, Chunk and Document. */
export interface SourceRef {
  marker: number;
  chunkId: string;
  documentId: string;
}

/** SelectedSource is the citation the source panel is showing. */
export interface SelectedSource extends SourceRef {
  /**
   * siblings are the sources of the same Document cited in the same answer,
   * unique by marker and in marker order, with this source among them.
   */
  siblings: SourceRef[];
}

/** MCPServerSource is where an MCP server entry comes from. */
export type MCPServerSource = 'config' | 'api';

/** MCPServerStatus is one MCP server's last connection outcome. */
export type MCPServerStatus =
  | 'connected'
  | 'failed'
  | 'conflict'
  | 'needs_reconnect'
  | 'not_connected';

/** MCPFailureCause is the fixed classification of an MCP failure. */
export type MCPFailureCause =
  | 'timeout'
  | 'canceled'
  | 'server_error'
  | 'transport'
  | 'unauthorized'
  | 'not_connected'
  | 'needs_reconnect'
  | 'secret_key_missing'
  | 'secret_unreadable'
  | 'storage';

/** MCPFailure is the log-safe classification of an MCP error. */
export interface MCPFailure {
  cause: MCPFailureCause;
  code?: number;
}

/** MCPAuthKind is how a stored MCP server authenticates. */
export type MCPAuthKind = 'none' | 'header' | 'oauth';

/** MCPServerAuth is a server's authentication; a secret is only ever "set". */
export interface MCPServerAuth {
  kind: MCPAuthKind;
  header_name?: string;
  header_value_set: boolean;
  client_id?: string;
  client_secret_set: boolean;
  oauth_connected: boolean;
}

/** MCPServer is one MCP server as GET /mcp-servers lists it. */
export interface MCPServer {
  name: string;
  source: MCPServerSource;
  transport: string;
  url?: string;
  timeout: string;
  tools: string[];
  /** offered_tools are every tool a connected server offers, sorted by name. */
  offered_tools: MCPToolInfo[];
  status: MCPServerStatus;
  missing_tools: string[];
  last_error: MCPFailure | null;
  auth: MCPServerAuth;
}

/** MCPServerAuthInput is the auth part of a create, update or test body. */
export interface MCPServerAuthInput {
  kind: MCPAuthKind;
  header_name?: string;
  header_value?: string;
  client_id?: string;
  client_secret?: string;
}

/** MCPServerCreate is the body of POST /mcp-servers. */
export interface MCPServerCreate {
  name: string;
  url: string;
  tools: string[];
  timeout?: string;
  auth?: MCPServerAuthInput;
}

/** MCPServerUpdate is the body of PUT /mcp-servers/{name}. */
export interface MCPServerUpdate {
  url: string;
  tools: string[];
  timeout?: string;
  auth?: MCPServerAuthInput;
}

/** MCPServerTestRequest is the body of POST /mcp-servers/test. */
export interface MCPServerTestRequest {
  url: string;
  timeout?: string;
  auth?: MCPServerAuthInput;
}

/** MCPToolInfo is one tool an MCP server offers. */
export interface MCPToolInfo {
  name: string;
  description: string;
}

/** MCPServerTestResult is what a test connection answers. */
export interface MCPServerTestResult {
  tools: MCPToolInfo[];
}

/** MCPServerConnectResult is what an OAuth connect answers. */
export interface MCPServerConnectResult {
  authorization_url?: string;
  status?: string;
}

/** OpenSource opens the source panel for a source from the clicked control. */
export type OpenSource = (source: SourceRef, trigger: HTMLButtonElement) => void;
