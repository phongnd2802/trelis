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

/** SelectedSource is the citation the source panel is showing. */
export interface SelectedSource {
  marker: number;
  chunkId: string;
  documentId: string;
}

/** OpenSource opens the source panel for a source from the clicked control. */
export type OpenSource = (source: SelectedSource, trigger: HTMLButtonElement) => void;
