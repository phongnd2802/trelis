//go:build integration

package integration

import (
	"encoding/json"
	"io"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/phongnd2802/trelis/internal/models/api"
	"github.com/phongnd2802/trelis/internal/prompts"
	"github.com/phongnd2802/trelis/internal/types"
)

func TestVersionNamesTheBuiltRevisionPromptsAndModels(t *testing.T) {
	tr := start(t)
	alice := tr.principalKey(t, "alice")

	resp := tr.get(t, "/version", alice)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /version = %d, want 200", resp.StatusCode)
	}
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read GET /version body: %v", err)
	}
	var envelope struct {
		Success bool              `json:"success"`
		Data    types.VersionInfo `json:"data"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil {
		t.Fatalf("decode GET /version: %v", err)
	}
	if !envelope.Success {
		t.Errorf("GET /version success = false, want true")
	}

	// buildBinary links integrationRevision with -X, so the answer proves the
	// linker path works end to end.
	if got, want := envelope.Data.Revision, integrationRevision; got != want {
		t.Errorf("revision = %q, want %q", got, want)
	}
	registry, err := prompts.Load()
	if err != nil {
		t.Fatalf("load prompts: %v", err)
	}
	if got, want := envelope.Data.PromptSet, registry.SetVersion(); got != want {
		t.Errorf("prompt_set = %q, want %q", got, want)
	}
	wantPrompts := make(map[string]string, len(registry.Names()))
	for _, name := range registry.Names() {
		wantPrompts[name] = registry.Version(name)
	}
	if !reflect.DeepEqual(envelope.Data.Prompts, wantPrompts) {
		t.Errorf("prompts = %v, want every Prompt Version %v", envelope.Data.Prompts, wantPrompts)
	}

	wantModels := map[string]types.ModelInfo{
		"chat":      {Model: chatModel, Protocol: string(api.APIOpenAICompletions)},
		"embedding": {Model: embeddingModel},
		"rerank":    {Model: rerankModel},
	}
	if !reflect.DeepEqual(envelope.Data.Models, wantModels) {
		t.Errorf("models = %v, want only the configured roles %v", envelope.Data.Models, wantModels)
	}

	body := string(raw)
	if strings.Contains(body, "base_url") {
		t.Error("GET /version body carries base_url, want no base URL")
	}
	if strings.Contains(body, tr.provider.URL()) {
		t.Error("GET /version body carries the model URL, want no base URL")
	}
}

func TestVersionWithoutAValidKeyIs401(t *testing.T) {
	tr := start(t)
	for _, key := range []string{"", "trelis_not-a-key"} {
		if resp := tr.get(t, "/version", key); resp.StatusCode != http.StatusUnauthorized {
			t.Errorf("GET /version with key %q = %d, want 401", key, resp.StatusCode)
		}
	}
}
