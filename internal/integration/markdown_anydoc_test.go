//go:build integration && anydoc

package integration

import (
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/phongnd2802/trelis/internal/application/service/file"
)

// TestADocxStoresTheMarkdownItsChunksIndexInto is the docx end-to-end path:
// the anydoc engine produces the text, Figures rewrites the kept image's link
// and skips the tiny one, and the served Markdown is the exact text every
// Chunk's rune offsets index into.
func TestADocxStoresTheMarkdownItsChunksIndexInto(t *testing.T) {
	tr := start(t)
	alice := tr.principalKey(t, "alice")
	id := tr.uploadBytes(t, alice, "figures.docx", figuresDocx(t, noisyPNG(t, 200, 200), onePixelPNG()))
	if doc := tr.waitForIngest(t, alice, id); doc.ParseStatus != "completed" {
		t.Fatalf("parse_status = %q (%q), want completed", doc.ParseStatus, doc.ParseError)
	}
	spans := tr.chunkSpans(t, id)
	if len(spans) == 0 {
		t.Fatal("the docx has no Chunks")
	}

	resp := tr.get(t, "/documents/"+id+"/markdown", alice)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET markdown = %d, want 200", resp.StatusCode)
	}
	if got := resp.Header.Get("Content-Type"); got != file.MarkdownContentType {
		t.Errorf("Content-Type = %q, want %s", got, file.MarkdownContentType)
	}
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read the parsed Markdown: %v", err)
	}
	markdown := string(body)
	if !strings.Contains(markdown, "figure:") {
		t.Errorf("served Markdown = %q, want the kept Figure's rewritten link", markdown)
	}
	if got := strings.Count(markdown, "]()"); got != 1 {
		t.Errorf("served Markdown has %d skipped image links, want the tiny image's: %q", got, markdown)
	}
	if strings.Contains(markdown, "images/") {
		t.Errorf("served Markdown still carries the parser's image path: %q", markdown)
	}
	assertMarkdownIndexesChunks(t, markdown, spans)
}
