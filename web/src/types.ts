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
