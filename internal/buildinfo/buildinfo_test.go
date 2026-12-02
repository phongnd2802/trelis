package buildinfo

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/phongnd2802/trelis/internal/config"
	"github.com/phongnd2802/trelis/internal/models/api"
	"github.com/phongnd2802/trelis/internal/prompts"
	"github.com/phongnd2802/trelis/internal/types"
)

// floatPtr builds a configured price, so the test can assert it
// never reaches the version information.
func floatPtr(v float64) *float64 { return &v }

func TestDescribeNamesTheRevisionEveryPromptAndEachConfiguredModel(t *testing.T) {
	registry, err := prompts.Load()
	if err != nil {
		t.Fatalf("load prompts: %v", err)
	}
	info := Describe(config.Models{
		Chat: config.ChatRole{
			Endpoint: config.Endpoint{
				BaseURL: "https://base-url-sentinel.example/v1",
				Model:   "gpt-4o-mini",
				APIKey:  "api-key-sentinel",
				Price: config.Price{
					InputPerMillion:  floatPtr(987654.321),
					OutputPerMillion: floatPtr(123456.789),
				},
			},
			Protocol: api.APIOpenAICompletions,
		},
		Embedding: config.EmbeddingRole{Endpoint: config.Endpoint{
			BaseURL: "https://base-url-sentinel.example/v1",
			Model:   "text-embedding-3-small",
			APIKey:  "api-key-sentinel",
		}},
	}, registry, config.Chunking{
		Strategy:        "recursive",
		ChunkSize:       512,
		ChunkOverlap:    80,
		MergePeers:      true,
		MinChunkSize:    128,
		ParentChild:     true,
		ParentChunkSize: 2048,
	}, types.TokenizerInfo{Name: "example/tokenizer@rev", SHA256: "abc123"})

	if info.Revision != Revision {
		t.Errorf("revision = %q, want %q", info.Revision, Revision)
	}
	if info.PromptSet != registry.SetVersion() {
		t.Errorf("prompt_set = %q, want %q", info.PromptSet, registry.SetVersion())
	}
	names := registry.Names()
	if len(info.Prompts) != len(names) {
		t.Errorf("prompts = %v, want every one of the %d names", info.Prompts, len(names))
	}
	for _, name := range names {
		if got, want := info.Prompts[name], registry.Version(name); got != want {
			t.Errorf("prompts[%q] = %q, want %q", name, got, want)
		}
	}

	chat, ok := info.Models["chat"]
	if !ok {
		t.Fatalf("models = %v, want a chat role", info.Models)
	}
	if chat.Model != "gpt-4o-mini" || chat.Protocol != string(api.APIOpenAICompletions) {
		t.Errorf("models.chat = %+v, want the chat model and its protocol", chat)
	}
	embedding, ok := info.Models["embedding"]
	if !ok {
		t.Fatalf("models = %v, want an embedding role", info.Models)
	}
	if embedding.Model != "text-embedding-3-small" || embedding.Protocol != "" {
		t.Errorf("models.embedding = %+v, want only the embedding model", embedding)
	}
	for _, role := range []string{"extraction", "judge", "rerank"} {
		if model, ok := info.Models[role]; ok {
			t.Errorf("models[%q] = %+v, want an unconfigured role left out", role, model)
		}
	}

	wantChunking := types.ChunkingInfo{
		Strategy:        "recursive",
		ChunkSize:       512,
		ChunkOverlap:    80,
		MergePeers:      true,
		MinChunkSize:    128,
		ParentChild:     true,
		ParentChunkSize: 2048,
	}
	if info.Chunking != wantChunking {
		t.Errorf("chunking = %+v, want the loaded configuration %+v", info.Chunking, wantChunking)
	}
	wantTokenizer := types.TokenizerInfo{Name: "example/tokenizer@rev", SHA256: "abc123"}
	if info.Tokenizer != wantTokenizer {
		t.Errorf("tokenizer = %+v, want %+v", info.Tokenizer, wantTokenizer)
	}

	raw, err := json.Marshal(info)
	if err != nil {
		t.Fatalf("marshal version information: %v", err)
	}
	for _, secret := range []string{"base-url-sentinel", "api-key-sentinel", "987654", "123456"} {
		if strings.Contains(string(raw), secret) {
			t.Errorf("version information carries %q, want no base URL, key or price", secret)
		}
	}
}
