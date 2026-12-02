package router

import (
	"encoding/json"
	"net/http"
	"reflect"
	"testing"

	"github.com/phongnd2802/trelis/internal/types"
)

func TestVersionReturnsTheInfoItWasBuiltWith(t *testing.T) {
	info := types.VersionInfo{
		Revision:  "a1b2c3d-dirty",
		PromptSet: "9f8e7d6c",
		Prompts:   map[string]string{"answer": "1a2b3c4d"},
		Models: map[string]types.ModelInfo{
			"chat": {Model: "gpt-4o-mini", Protocol: "openai-completions"},
		},
		Chunking: types.ChunkingInfo{
			Strategy:        "recursive",
			ChunkSize:       512,
			ChunkOverlap:    80,
			MergePeers:      true,
			MinChunkSize:    128,
			ParentChild:     true,
			ParentChunkSize: 2048,
		},
		Tokenizer: types.TokenizerInfo{Name: "Qwen/Qwen3-Embedding-8B@rev", SHA256: "abc123"},
	}
	h := newRouterWithVersion(keyring{"trelis_alice": alice}, info, false)
	rec := get(t, h, "/version", "Bearer trelis_alice")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /version = %d %s, want 200", rec.Code, rec.Body)
	}
	var envelope struct {
		Success bool              `json:"success"`
		Data    types.VersionInfo `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &envelope); err != nil {
		t.Fatalf("decode envelope: %v", err)
	}
	if !envelope.Success {
		t.Error("success = false, want true")
	}
	if !reflect.DeepEqual(envelope.Data, info) {
		t.Errorf("data = %+v, want %+v", envelope.Data, info)
	}
}

func TestVersionNeedsAValidKey(t *testing.T) {
	h := newRouterWithVersion(keyring{"trelis_alice": alice}, types.VersionInfo{}, false)
	for _, authz := range []string{"", "Bearer trelis_wrong"} {
		if rec := get(t, h, "/version", authz); rec.Code != http.StatusUnauthorized {
			t.Errorf("Authorization %q: GET /version = %d, want 401", authz, rec.Code)
		}
	}
}
