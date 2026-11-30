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
}

/** DocumentInfo is the Document metadata the source panel shows. */
export interface DocumentInfo {
  id: string;
  title: string;
  file_name: string;
  file_type: string;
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

/** AgentStepStatus is where one tool call of an Agent Answer stands. */
export type AgentStepStatus = 'running' | 'done' | 'error';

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

/** SelectedSource is the citation the source panel is showing. */
export interface SelectedSource {
  marker: number;
  chunkId: string;
  documentId: string;
}

/** OpenSource opens the source panel for a source from the clicked control. */
export type OpenSource = (source: SelectedSource, trigger: HTMLButtonElement) => void;
