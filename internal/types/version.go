package types

// VersionInfo is what GET /version answers: the code revision this build
// carries, the Prompt Set Version, every prompt's Prompt Version and the model
// each configured role calls. It never carries a base URL, key or price.
type VersionInfo struct {
	Revision  string               `json:"revision"`
	PromptSet string               `json:"prompt_set"`
	Prompts   map[string]string    `json:"prompts"`
	Models    map[string]ModelInfo `json:"models"`
}

// ModelInfo is one configured model role in VersionInfo: the model it calls
// and, for a chat role, the wire protocol it speaks. Embedding and rerank
// roles have no protocol.
type ModelInfo struct {
	Model    string `json:"model"`
	Protocol string `json:"protocol,omitempty"`
}
