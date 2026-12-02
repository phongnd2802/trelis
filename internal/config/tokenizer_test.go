package config

import (
	"strings"
	"testing"
)

func TestTokenizerDefaultsAreRegistered(t *testing.T) {
	cfg, err := Load(writeConfig(t, validYAML))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	got := cfg.Models.Embedding.Tokenizer
	if got.Name != DefaultTokenizerName {
		t.Errorf("tokenizer.name = %q, want %q", got.Name, DefaultTokenizerName)
	}
	if got.Path != DefaultTokenizerPath {
		t.Errorf("tokenizer.path = %q, want %q", got.Path, DefaultTokenizerPath)
	}
	if got.SHA256 != DefaultTokenizerSHA256 {
		t.Errorf("tokenizer.sha256 = %q, want %q", got.SHA256, DefaultTokenizerSHA256)
	}
}

func TestTokenizerEnvOverridesEachKey(t *testing.T) {
	t.Setenv("TRELIS_MODELS_EMBEDDING_TOKENIZER_PATH", "/tmp/tokenizer.json")
	t.Setenv("TRELIS_MODELS_EMBEDDING_TOKENIZER_NAME", "example/model@rev")

	cfg, err := Load(writeConfig(t, validYAML))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	got := cfg.Models.Embedding.Tokenizer
	if got.Path != "/tmp/tokenizer.json" || got.Name != "example/model@rev" {
		t.Errorf("tokenizer = %+v, want the env values", got)
	}
	if got.SHA256 != DefaultTokenizerSHA256 {
		t.Errorf("tokenizer.sha256 = %q, want the default", got.SHA256)
	}
}

func TestTokenizerValidation(t *testing.T) {
	tests := []struct {
		name    string
		env     map[string]string
		wantMsg string
	}{
		{"missing name", map[string]string{"TRELIS_MODELS_EMBEDDING_TOKENIZER_NAME": " "}, "tokenizer.name"},
		{"missing path", map[string]string{"TRELIS_MODELS_EMBEDDING_TOKENIZER_PATH": " "}, "tokenizer.path"},
		{"short sha256", map[string]string{"TRELIS_MODELS_EMBEDDING_TOKENIZER_SHA256": "abc123"}, "tokenizer.sha256"},
		{"non-hex sha256", map[string]string{"TRELIS_MODELS_EMBEDDING_TOKENIZER_SHA256": strings.Repeat("z", 64)}, "tokenizer.sha256"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			for key, value := range tt.env {
				t.Setenv(key, value)
			}
			_, err := Load(writeConfig(t, validYAML))
			if err == nil {
				t.Fatal("Load succeeded, want an error")
			}
			if !strings.Contains(err.Error(), tt.wantMsg) {
				t.Errorf("error %q does not mention %q", err, tt.wantMsg)
			}
		})
	}
}
