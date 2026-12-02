//go:build hftokenizers && cgo

package chunker

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/daulet/tokenizers"
)

// The pinned tokenizer.json. The path and digest are repeated here because
// internal/config imports this package; internal/tokenizer's tests load the
// same values through the config.
const (
	linkedTokenizerPath   = "../../third_party/tokenizers/qwen3-embedding-8b/tokenizer.json"
	linkedTokenizerSHA256 = "83cdf8c3a34f68862319cb1810ee7b1e2c0a44e0864ae930194ddb76bb7feb8d"
)

// realTokenizer is the pinned Qwen3 tokenizer loaded the way the server
// loads it, without importing internal/tokenizer (which imports this
// package).
type realTokenizer struct {
	tokenizer *tokenizers.Tokenizer
}

// Count returns text's tokens without special tokens.
func (r realTokenizer) Count(text string) int {
	if text == "" {
		return 0
	}
	ids, _ := r.tokenizer.Encode(text, false)
	return len(ids)
}

func loadRealTokenizer(t *testing.T) realTokenizer {
	t.Helper()
	path := linkedTokenizerPath
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v (run `make tokenizer`)", path, err)
	}
	digest := sha256.Sum256(data)
	if got := hex.EncodeToString(digest[:]); got != linkedTokenizerSHA256 {
		t.Fatalf("%s sha256 = %s, want %s", path, got, linkedTokenizerSHA256)
	}
	tok, err := tokenizers.FromBytes(data)
	if err != nil {
		t.Fatalf("parse %s: %v", path, err)
	}
	return realTokenizer{tokenizer: tok}
}

// assertRealTokenBudget checks the invariant with the protected-span case and
// the two documented exceptions, and nothing else: a header over ChunkSize/2
// (sectionBudget's floor), and a table up to the Document's ChunkSize kept
// whole inside a tighter section.
func assertRealTokenBudget(t *testing.T, text string, chunks []Chunk, cfg SplitterConfig, tok Tokenizer) {
	t.Helper()
	protected := protectedSpans(text)
	protectedRunes := toRuneSpans(text, protected)
	runes := []rune(text)
	for i, c := range chunks {
		if withinSpan(protectedRunes, runes, c) {
			continue
		}
		n := tok.Count(c.EmbeddingContent())
		headerCost := contextCost(tok, c.ContextHeader)
		allowed := cfg.ChunkSize
		if headerCost > cfg.ChunkSize/2 {
			allowed = cfg.ChunkSize/2 + headerCost
		}
		for j, s := range protectedRunes {
			if isTableSpan(text, protected[j]) &&
				c.Start <= s.start && c.End == s.end &&
				tok.Count(text[protected[j].start:protected[j].end]) <= cfg.ChunkSize {
				allowed = max(allowed, n)
				break
			}
		}
		if n > allowed {
			t.Errorf("chunk %d embeds %d tokens, over the %d allowed: %q",
				i, n, allowed, shortText(c.EmbeddingContent(), 60))
		}
	}
}

// TestSplitFitsTheRealTokenizerBudget splits a Vietnamese and an English
// document with the pinned tokenizer. Neither holds a protected span, so
// every Chunk must fit its token budget exactly.
func TestSplitFitsTheRealTokenizerBudget(t *testing.T) {
	tok := loadRealTokenizer(t)
	cfg := DefaultConfig()
	cfg.Tokenizer = tok
	cfg.ChunkSize = 64
	cfg.ChunkOverlap = 16
	cfg.MinChunkSize = 24
	cfg.Strategy = StrategyAuto

	var tokensPerRune [2]float64
	for i, name := range []string{"vietnamese.md", "english.md"} {
		data, err := os.ReadFile("testdata/" + name)
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		text := string(data)
		chunks := Split(text, cfg)
		if len(chunks) < 2 {
			t.Fatalf("%s: got %d chunks, want it split at %d tokens", name, len(chunks), cfg.ChunkSize)
		}
		for j, c := range chunks {
			if n := tok.Count(c.EmbeddingContent()); n > cfg.ChunkSize {
				t.Errorf("%s chunk %d embeds %d tokens, over %d: %q",
					name, j, n, cfg.ChunkSize, shortText(c.EmbeddingContent(), 60))
			}
		}
		tokensPerRune[i] = float64(tok.Count(text)) / float64(utf8.RuneCountInString(text))
	}
	if tokensPerRune[0] <= tokensPerRune[1] {
		t.Errorf("Vietnamese %.3f tokens/rune is not above English %.3f",
			tokensPerRune[0], tokensPerRune[1])
	}
}

// TestHeadingTierFitsTheRealTokenizerBudget exercises nested breadcrumbs and
// a table with the real tokenizer, where the joined header can push a Chunk
// over the size if the splitter only counted Content.
func TestHeadingTierFitsTheRealTokenizerBudget(t *testing.T) {
	tok := loadRealTokenizer(t)
	cfg := DefaultConfig()
	cfg.Tokenizer = tok
	cfg.ChunkSize = 64
	cfg.ChunkOverlap = 16
	cfg.MinChunkSize = 24
	cfg.Strategy = StrategyAuto

	for _, name := range []string{"vietnamese-headings.md", "english-headings.md"} {
		data, err := os.ReadFile("testdata/" + name)
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		text := string(data)
		chunks, diag := SplitWithDiagnostics(text, cfg)
		if diag.SelectedTier != TierHeading {
			t.Fatalf("%s: selected %q, want the heading tier", name, diag.SelectedTier)
		}
		assertPositions(t, text, chunks)
		assertRealTokenBudget(t, text, chunks, cfg, tok)
	}
}

// shortText shortens s to at most n runes for an error message.
func shortText(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return strings.TrimSpace(string(r[:n])) + "…"
}
