//go:build integration

package integration

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/phongnd2802/trelis/internal/application/service/file"
	apperrors "github.com/phongnd2802/trelis/internal/errors"
)

// chunkSpan is one stored Chunk's text and the rune range of the parsed
// Markdown it indexes.
type chunkSpan struct {
	content    string
	start, end int
}

// chunkSpans reads the offsets of every stored Chunk of a Document.
func (tr *trelis) chunkSpans(t *testing.T, documentID string) []chunkSpan {
	t.Helper()
	rows, err := tr.pgConn(t).Query(context.Background(),
		"SELECT content, start_offset, end_offset FROM chunks WHERE document_id = $1 ORDER BY seq", documentID)
	if err != nil {
		t.Fatalf("select Chunk offsets of %s: %v", documentID, err)
	}
	defer rows.Close()
	var spans []chunkSpan
	for rows.Next() {
		var span chunkSpan
		if err := rows.Scan(&span.content, &span.start, &span.end); err != nil {
			t.Fatal(err)
		}
		spans = append(spans, span)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return spans
}

// serveParsedMarkdown GETs one Document's parsed Markdown and returns the
// response status and body.
func (tr *trelis) serveParsedMarkdown(t *testing.T, key, documentID string) (int, []byte) {
	t.Helper()
	resp := tr.get(t, "/documents/"+documentID+"/markdown", key)
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read parsed Markdown of %s: %v", documentID, err)
	}
	return resp.StatusCode, body
}

// assertMarkdownIndexesChunks checks every Chunk of documentID is the exact
// rune slice of markdown its offsets name.
func assertMarkdownIndexesChunks(t *testing.T, markdown string, spans []chunkSpan) {
	t.Helper()
	if len(spans) == 0 {
		t.Fatal("the Document has no Chunks to check")
	}
	runes := []rune(markdown)
	for _, span := range spans {
		if span.start < 0 || span.end > len(runes) || span.start > span.end {
			t.Fatalf("Chunk offsets [%d:%d] fall outside the %d-rune Markdown", span.start, span.end, len(runes))
		}
		if got := string(runes[span.start:span.end]); got != span.content {
			t.Errorf("Markdown[%d:%d] = %q, want the Chunk's content %q", span.start, span.end, got, span.content)
		}
	}
}

// TestAParsedDocumentsMarkdownIndexesEveryChunkAndFollowsTheUpload is the
// end-to-end parsed-Markdown path: ingest stores the exact text its Chunks
// index into, the route serves it, a re-upload replaces it and a delete
// removes it with every other object of the Document.
func TestAParsedDocumentsMarkdownIndexesEveryChunkAndFollowsTheUpload(t *testing.T) {
	tr := start(t)
	alice := tr.principalKey(t, "alice")
	bob := tr.principalKey(t, "bob")

	var v1 strings.Builder
	v1.WriteString("# Bản ghi chú\n\nuniqueverbalpha là phiên bản đầu tiên.\n\n")
	for i := range 12 {
		fmt.Fprintf(&v1, "## Điều %d\n\nNội dung điều %d nói về một chủ đề riêng. %s\n\n",
			i+1, i+1, strings.Repeat("Câu này được lặp lại để đoạn văn dài hơn một Chunk. ", 3))
	}
	content := v1.String()
	id := tr.upload(t, alice, "notes.md", content)
	if doc := tr.waitForIngest(t, alice, id); doc.ParseStatus != "completed" {
		t.Fatalf("parse_status = %q (%q), want completed", doc.ParseStatus, doc.ParseError)
	}

	documentID := uuid.MustParse(id)
	oldUpload := tr.documentUploadID(t, id)
	oldKey := file.MarkdownKey(documentID, uuid.MustParse(oldUpload))
	if !containsKey(tr.objects(t), oldKey) {
		t.Fatalf("bucket holds %v, want the parsed Markdown at %s", tr.objects(t), oldKey)
	}

	spans := tr.chunkSpans(t, id)
	if len(spans) < 2 {
		t.Fatalf("the Document has %d Chunks, want several to index into one Markdown", len(spans))
	}

	resp := tr.get(t, "/documents/"+id+"/markdown", alice)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET markdown = %d, want 200", resp.StatusCode)
	}
	for header, want := range map[string]string{
		"Content-Type":            file.MarkdownContentType,
		"X-Content-Type-Options":  "nosniff",
		"Content-Security-Policy": "sandbox",
		"Cache-Control":           "private, no-store",
	} {
		if got := resp.Header.Get(header); got != want {
			t.Errorf("%s = %q, want %q", header, got, want)
		}
	}
	if got := resp.Header.Get("Content-Disposition"); got != "" {
		t.Errorf("Content-Disposition = %q, want none for an inline answer", got)
	}
	served, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read the parsed Markdown: %v", err)
	}
	if string(served) != content {
		t.Errorf("served Markdown = %q, want the Source File's text %q", served, content)
	}
	assertMarkdownIndexesChunks(t, string(served), spans)

	if code, body := tr.serveParsedMarkdown(t, bob, id); code != http.StatusNotFound {
		t.Errorf("bob GET markdown = %d %q, want 404", code, body)
	}

	// A re-upload replaces the parsed Markdown under a new upload, and the
	// old upload's object goes once the new Chunks are committed.
	const v2 = "# Phiên bản hai\n\nuniqueverbbeta là phiên bản thứ hai.\n"
	replace := tr.replaceDocument(t, alice, id, "notes-v2.md", v2)
	if replace.StatusCode != http.StatusOK {
		t.Fatalf("PUT v2 = %d, want 200", replace.StatusCode)
	}
	if doc := tr.waitForIngest(t, alice, id); doc.ParseStatus != "completed" {
		t.Fatalf("v2 parse_status = %q (%q), want completed", doc.ParseStatus, doc.ParseError)
	}
	newUpload := tr.documentUploadID(t, id)
	if newUpload == oldUpload {
		t.Fatalf("upload ID after the re-upload = %s, want a new one", newUpload)
	}
	tr.waitForUploadObjectsGone(t, id, oldUpload)
	newKey := file.MarkdownKey(documentID, uuid.MustParse(newUpload))
	keys := tr.objects(t)
	if containsKey(keys, oldKey) {
		t.Errorf("bucket holds %v, still the replaced upload's %s", keys, oldKey)
	}
	if !containsKey(keys, newKey) {
		t.Errorf("bucket holds %v, want the new upload's parsed Markdown at %s", keys, newKey)
	}
	code, served := tr.serveParsedMarkdown(t, alice, id)
	if code != http.StatusOK || string(served) != v2 {
		t.Errorf("GET markdown after the re-upload = %d %q, want 200 with %q", code, served, v2)
	}
	assertMarkdownIndexesChunks(t, string(served), tr.chunkSpans(t, id))

	// The delete cleanup removes the whole Document prefix, the parsed
	// Markdown included.
	if resp := tr.deleteDocument(t, alice, id); resp.StatusCode != http.StatusNoContent {
		t.Fatalf("DELETE = %d, want 204", resp.StatusCode)
	}
	tr.waitForObjectsGone(t, id)
	if code, body := tr.serveParsedMarkdown(t, alice, id); code != http.StatusNotFound {
		t.Errorf("GET markdown after the delete = %d %q, want 404", code, body)
	}
}

// TestADocumentWithNoStoredMarkdownAnswersMarkdownNotStored covers the
// expected miss: a Source File that cannot be parsed leaves no parsed
// Markdown, and the route answers the distinct not-found error rather than
// the missing-Document one.
func TestADocumentWithNoStoredMarkdownAnswersMarkdownNotStored(t *testing.T) {
	tr := start(t)
	alice := tr.principalKey(t, "alice")
	id := tr.uploadBytes(t, alice, "broken.docx", []byte("not a zip"))
	if doc := tr.waitForIngest(t, alice, id); doc.ParseStatus != "failed" {
		t.Fatalf("parse_status = %q (%q), want failed", doc.ParseStatus, doc.ParseError)
	}

	resp := tr.get(t, "/documents/"+id+"/markdown", alice)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("GET markdown = %d, want 404", resp.StatusCode)
	}
	var out struct {
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatalf("decode the 404 answer: %v", err)
	}
	if want := apperrors.NewMarkdownNotStoredError().Message; out.Error.Message != want {
		t.Errorf("error message = %q, want %q", out.Error.Message, want)
	}
}

// containsKey reports whether keys holds key.
func containsKey(keys []string, key string) bool {
	for _, stored := range keys {
		if stored == key {
			return true
		}
	}
	return false
}
