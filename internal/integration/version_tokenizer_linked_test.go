//go:build integration && hftokenizers

package integration

import (
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/phongnd2802/trelis/internal/chunker"
	"github.com/phongnd2802/trelis/internal/config"
	"github.com/phongnd2802/trelis/internal/tokenizer"
	"github.com/phongnd2802/trelis/internal/types"
)

// realTokenizerPath is the pinned tokenizer.json from the repository root,
// absolute because the harness server runs with internal/integration as its
// working directory.
func realTokenizerPath(t *testing.T) string {
	t.Helper()
	path, err := filepath.Abs(filepath.Join("..", "..", config.DefaultTokenizerPath))
	if err != nil {
		t.Fatalf("resolve %s: %v", config.DefaultTokenizerPath, err)
	}
	return path
}

func loadRealTokenizer(t *testing.T) (string, chunker.Tokenizer) {
	t.Helper()
	path := realTokenizerPath(t)
	tok, _, err := tokenizer.Load(config.Tokenizer{
		Name:   config.DefaultTokenizerName,
		Path:   path,
		SHA256: config.DefaultTokenizerSHA256,
	})
	if err != nil {
		t.Fatalf("load the real tokenizer: %v (run `make tokenizer`)", err)
	}
	return path, tok
}

func TestVersionReportsTheRealTokenizer(t *testing.T) {
	path, _ := loadRealTokenizer(t)
	tr := startWith(t, "TRELIS_MODELS_EMBEDDING_TOKENIZER_PATH="+path)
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
		Data types.VersionInfo `json:"data"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil {
		t.Fatalf("decode GET /version: %v", err)
	}
	got := envelope.Data.Tokenizer
	if got.Name != config.DefaultTokenizerName {
		t.Errorf("tokenizer.name = %q, want %q", got.Name, config.DefaultTokenizerName)
	}
	if got.SHA256 != config.DefaultTokenizerSHA256 {
		t.Errorf("tokenizer.sha256 = %q, want the pinned digest", got.SHA256)
	}
}

// TestIngestChunksVietnameseWithinTheRealTokenBudget checks the invariant on
// stored Chunks: what ingest wrote for a Vietnamese Document fits the token
// budget the server reported it uses.
func TestIngestChunksVietnameseWithinTheRealTokenBudget(t *testing.T) {
	const budget = 64
	path, tok := loadRealTokenizer(t)
	tr := startWith(t,
		"TRELIS_MODELS_EMBEDDING_TOKENIZER_PATH="+path,
		"TRELIS_CHUNKING_CHUNK_SIZE=64",
		"TRELIS_CHUNKING_CHUNK_OVERLAP=16",
		"TRELIS_CHUNKING_MIN_CHUNK_SIZE=16",
	)
	alice := tr.principalKey(t, "alice")
	sample, err := os.ReadFile("../chunker/testdata/vietnamese.md")
	if err != nil {
		t.Fatalf("read the Vietnamese sample: %v", err)
	}
	if utf8.RuneCountInString(string(sample)) < 4*budget {
		t.Fatalf("the sample is too short to split at %d tokens", budget)
	}
	id := tr.upload(t, alice, "vietnamese.md", string(sample))
	doc := tr.waitForIngest(t, alice, id)
	if doc.ParseStatus != "completed" {
		t.Fatalf("parse_status = %q (%q), want completed", doc.ParseStatus, doc.ParseError)
	}

	chunks := tr.chunks(t, id)
	if len(chunks) < 2 {
		t.Fatalf("got %d Chunks, want the sample split at %d tokens", len(chunks), budget)
	}
	for i, c := range chunks {
		text := strings.TrimSpace(c.content)
		if c.header != "" {
			text = c.header + "\n\n" + text
		}
		if n := tok.Count(text); n > budget {
			t.Errorf("Chunk %d embeds %d tokens, over the %d budget: %q", i, n, budget, text)
		}
	}
}
