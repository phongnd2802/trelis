//go:build hftokenizers && cgo

package tokenizer

/*
#cgo linux LDFLAGS: -Wl,--allow-multiple-definition
#cgo darwin LDFLAGS: -Wl,-multiply_defined,suppress
*/
import "C"

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/daulet/tokenizers"
	"go.uber.org/zap"

	"github.com/phongnd2802/trelis/internal/chunker"
	"github.com/phongnd2802/trelis/internal/config"
	"github.com/phongnd2802/trelis/internal/types"
)

// Load reads cfg.Path, checks its SHA-256 against cfg.SHA256 and returns the
// embedding model's tokenizer. A missing file or a digest mismatch is an
// error naming the path and `make tokenizer`, because both mean the build
// would count a different model's tokens.
func Load(cfg config.Tokenizer) (chunker.Tokenizer, types.TokenizerInfo, error) {
	data, err := os.ReadFile(cfg.Path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, types.TokenizerInfo{}, fmt.Errorf(
				"tokenizer: %s is missing; run `make tokenizer` to fetch it", cfg.Path)
		}
		return nil, types.TokenizerInfo{}, fmt.Errorf("tokenizer: read %s: %w", cfg.Path, err)
	}
	digest := sha256.Sum256(data)
	got := hex.EncodeToString(digest[:])
	if got != cfg.SHA256 {
		return nil, types.TokenizerInfo{}, fmt.Errorf(
			"tokenizer: %s has sha256 %s, want %s; run `make tokenizer` to fetch the pinned file",
			cfg.Path, got, cfg.SHA256)
	}
	// Count encodes with addSpecialTokens=false, matching an embeddings
	// request: Trelis adds none to the text it sends.
	tok, err := tokenizers.FromBytes(data)
	if err != nil {
		return nil, types.TokenizerInfo{}, fmt.Errorf("tokenizer: parse %s: %w", cfg.Path, err)
	}
	return &realTokenizer{tokenizer: tok}, types.TokenizerInfo{Name: cfg.Name, SHA256: got}, nil
}

// realTokenizer wraps the cgo tokenizer. The Rust tokenizer is stateless for
// encoding, but a mutex makes one instance safe for the concurrent ingest
// activities that share it without relying on that promise.
//
// The anydoc archive and libtokenizers.a each carry a Rust std built by a
// different rustc, so both define rust_eh_personality; the cgo LDFLAGS above
// let the linker keep the first definition.
type realTokenizer struct {
	mu        sync.Mutex
	tokenizer *tokenizers.Tokenizer
}

// Count returns text's token count without special tokens. Invalid UTF-8 is
// replaced before encoding, because the embeddings request would not carry
// raw invalid bytes; if the encoder still fails, the failure is logged and a
// rune count is the conservative fallback, because it is never below the
// token count.
func (t *realTokenizer) Count(text string) int {
	if text == "" {
		return 0
	}
	clean := strings.ToValidUTF8(text, "\uFFFD")
	t.mu.Lock()
	defer t.mu.Unlock()
	ids, _, err := t.tokenizer.EncodeErr(clean, false)
	if err != nil {
		zap.L().Warn("tokenizer: encode failed, counting runes", zap.Error(err)) //nolint:forbidigo // Count has no context; this is the context-free fallback.
		return utf8.RuneCountInString(clean)
	}
	return len(ids)
}
