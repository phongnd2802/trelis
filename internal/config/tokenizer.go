package config

import (
	"encoding/hex"
	"fmt"
	"strings"
)

// The pinned embedding model tokenizer. Chunk sizes are counted in this
// tokenizer's tokens, so the name, file and digest travel together: a
// different tokenizer.json is a different size unit.
const (
	// DefaultTokenizerName names the exact model revision whose tokenizer
	// counts Chunk sizes.
	DefaultTokenizerName = "Qwen/Qwen3-Embedding-8B@1d8ad4ca9b3dd8059ad90a75d4983776a23d44af"
	// DefaultTokenizerPath is where scripts/fetch-tokenizer.sh puts the
	// tokenizer file, relative to the repository root.
	DefaultTokenizerPath = "third_party/tokenizers/qwen3-embedding-8b/tokenizer.json"
	// DefaultTokenizerSHA256 is the sha256 of tokenizer.json at
	// DefaultTokenizerName.
	DefaultTokenizerSHA256 = "83cdf8c3a34f68862319cb1810ee7b1e2c0a44e0864ae930194ddb76bb7feb8d"
)

// Tokenizer pinpoints the tokenizer a server counts Chunk sizes with. Every
// field is required: a path without its digest could silently count a
// different model's tokens.
type Tokenizer struct {
	// Name names the model revision the file came from, e.g.
	// Qwen/Qwen3-Embedding-8B@<commit>.
	Name string `mapstructure:"name"`
	// Path is the tokenizer.json to load.
	Path string `mapstructure:"path"`
	// SHA256 is the file's expected digest, lowercase hex.
	SHA256 string `mapstructure:"sha256"`
}

// validate checks that the tokenizer pin is complete and its digest is a
// SHA-256. It runs even when the embedding role names no provider: chunking
// counts tokens whether or not ingest embeds them.
func (t Tokenizer) validate(key string) []error {
	var errs []error
	if strings.TrimSpace(t.Name) == "" {
		errs = append(errs, fmt.Errorf("%s.name is required", key))
	}
	if strings.TrimSpace(t.Path) == "" {
		errs = append(errs, fmt.Errorf("%s.path is required", key))
	}
	digest, err := hex.DecodeString(t.SHA256)
	if err != nil || len(digest) != 32 || t.SHA256 != strings.ToLower(t.SHA256) {
		errs = append(errs, fmt.Errorf("%s.sha256 must be 64 lowercase hex characters", key))
	}
	return errs
}
