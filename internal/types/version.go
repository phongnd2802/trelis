package types

// VersionInfo is what GET /version answers: the code revision this build
// carries, the Prompt Set Version, every prompt's Prompt Version, the model
// each configured role calls, the tokenizer Chunk sizes are counted with and
// the effective chunking configuration. It never carries a base URL, key or
// price.
type VersionInfo struct {
	Revision  string               `json:"revision"`
	PromptSet string               `json:"prompt_set"`
	Prompts   map[string]string    `json:"prompts"`
	Models    map[string]ModelInfo `json:"models"`
	Tokenizer TokenizerInfo        `json:"tokenizer"`
	Chunking  ChunkingInfo         `json:"chunking"`
}

// TokenizerInfo names the tokenizer Chunk sizes are counted with. A build
// without the real tokenizer reports "estimate" and no digest.
type TokenizerInfo struct {
	Name   string `json:"name"`
	SHA256 string `json:"sha256,omitempty"`
}

// ChunkingInfo is the chunking configuration the server loaded, so a reader
// can tell which settings an ingest actually ran with.
type ChunkingInfo struct {
	Strategy        string `json:"strategy"`
	ChunkSize       int    `json:"chunk_size"`
	ChunkOverlap    int    `json:"chunk_overlap"`
	MergePeers      bool   `json:"merge_peers"`
	MinChunkSize    int    `json:"min_chunk_size"`
	ParentChild     bool   `json:"parent_child"`
	ParentChunkSize int    `json:"parent_chunk_size"`
}

// ModelInfo is one configured model role in VersionInfo: the model it calls
// and, for a chat role, the wire protocol it speaks. Embedding and rerank
// roles have no protocol.
type ModelInfo struct {
	Model    string `json:"model"`
	Protocol string `json:"protocol,omitempty"`
}
