//go:build integration && anydoc

package integration

import (
	"encoding/json"
	"net/http"
	"os"
	"slices"
	"strings"
	"testing"
)

// TestADocxAnydocRejectsIsConvertedWithDocling covers #76 end to end: a
// Source File the anydoc engine rejects is sent to the fake docling-serve,
// its Markdown becomes the parsed text, the Document records the parser, and
// its Chunks carry the pages the layout mapped.
func TestADocxAnydocRejectsIsConvertedWithDocling(t *testing.T) {
	docling, submissions := fakeDoclingServe(t)
	tr := startWith(t,
		"TRELIS_PARSING_DOCLING_BASE_URL="+docling.URL,
		"TRELIS_PARSING_DOCLING_POLL_INTERVAL=10ms",
		"TRELIS_PARSING_DOCLING_TIMEOUT=30s",
	)
	alice := tr.principalKey(t, "alice")
	id := tr.uploadBytes(t, alice, "scan.docx", []byte("not a zip"))
	doc := tr.waitForIngest(t, alice, id)
	if doc.ParseStatus != "completed" {
		t.Fatalf("parse_status = %q (%q), want completed", doc.ParseStatus, doc.ParseError)
	}
	if doc.Parser == nil || *doc.Parser != "docling" {
		t.Errorf("parser = %v, want docling", doc.Parser)
	}
	if submissions.Count() == 0 {
		t.Error("docling-serve received no submission, want the rejected docx converted")
	}

	pages := tr.chunkPages(t, id)
	if len(pages) == 0 {
		t.Fatal("no Chunks stored for the converted Document")
	}
	for chunkID, stored := range pages {
		if !slices.Equal(stored, []int{1}) {
			t.Errorf("Chunk %s pages = %v, want [1] from the layout", chunkID, stored)
		}
		resp := tr.get(t, "/chunks/"+chunkID, alice)
		var out struct {
			Data struct {
				Pages []int `json:"pages"`
			} `json:"data"`
		}
		if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
			t.Fatalf("GET /chunks/%s: %v", chunkID, err)
		}
		if resp.StatusCode != http.StatusOK || !slices.Equal(out.Data.Pages, []int{1}) {
			t.Errorf("GET /chunks/%s = %d with pages %v, want 200 and [1]", chunkID, resp.StatusCode, out.Data.Pages)
		}
	}
}

// TestASourceFileNeedingConversionFailsWhenDoclingIsOff checks the disabled
// side: with no Docling base URL the same docx fails with "OCR not configured"
// and nothing is sent anywhere.
func TestASourceFileNeedingConversionFailsWhenDoclingIsOff(t *testing.T) {
	tr := startWith(t, "TRELIS_PARSING_DOCLING_BASE_URL=")
	alice := tr.principalKey(t, "alice")
	id := tr.uploadBytes(t, alice, "scan.docx", []byte("not a zip"))
	doc := tr.waitForIngest(t, alice, id)
	if doc.ParseStatus != "failed" {
		t.Fatalf("parse_status = %q, want failed", doc.ParseStatus)
	}
	if doc.ParseError != "OCR not configured" {
		t.Errorf("parse_error = %q, want %q", doc.ParseError, "OCR not configured")
	}
	if chunks := tr.chunkContents(t, id); len(chunks) != 0 {
		t.Errorf("Chunks = %q, want none for a Document that needs conversion", chunks)
	}
}

// TestAnImageOnlyPDFIsConvertedWithDocling is the scanned-PDF acceptance
// path: the committed fixture has no text layer, anydoc reports its own error
// for it, the fallback converts it, and the Document's readable Chunks carry
// the layout's page.
func TestAnImageOnlyPDFIsConvertedWithDocling(t *testing.T) {
	docling, submissions := fakeDoclingServe(t)
	tr := startWith(t,
		"TRELIS_PARSING_DOCLING_BASE_URL="+docling.URL,
		"TRELIS_PARSING_DOCLING_POLL_INTERVAL=10ms",
		"TRELIS_PARSING_DOCLING_TIMEOUT=30s",
	)
	content, err := os.ReadFile("../parser/docling/testdata/scanned.pdf")
	if err != nil {
		t.Fatalf("read the scanned fixture: %v", err)
	}
	alice := tr.principalKey(t, "alice")
	id := tr.uploadBytes(t, alice, "scanned.pdf", content)
	doc := tr.waitForIngest(t, alice, id)
	if doc.ParseStatus != "completed" {
		t.Fatalf("parse_status = %q (%q), want completed", doc.ParseStatus, doc.ParseError)
	}
	if doc.Parser == nil || *doc.Parser != "docling" {
		t.Errorf("parser = %v, want docling", doc.Parser)
	}
	if submissions.Count() == 0 {
		t.Error("docling-serve received no submission, want the scanned PDF converted")
	}

	contents := tr.chunkContents(t, id)
	if len(contents) == 0 {
		t.Fatal("no readable Chunks stored for the scanned PDF")
	}
	joined := strings.ToLower(strings.Join(contents, "\n"))
	if !strings.Contains(joined, "scanned invoice") {
		t.Errorf("Chunks = %q, want the converted text", contents)
	}
	pages := tr.chunkPages(t, id)
	if len(pages) == 0 {
		t.Fatal("no Chunks found in the database")
	}
	for chunkID, stored := range pages {
		if !slices.Equal(stored, []int{1}) {
			t.Errorf("Chunk %s pages = %v, want [1] from the layout", chunkID, stored)
		}
		resp := tr.get(t, "/chunks/"+chunkID, alice)
		var out struct {
			Data struct {
				Content string `json:"content"`
				Pages   []int  `json:"pages"`
			} `json:"data"`
		}
		if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
			t.Fatalf("GET /chunks/%s: %v", chunkID, err)
		}
		if resp.StatusCode != http.StatusOK || out.Data.Content == "" ||
			!slices.Equal(out.Data.Pages, []int{1}) {
			t.Errorf("GET /chunks/%s = %d with content %q and pages %v, want 200, text and [1]",
				chunkID, resp.StatusCode, out.Data.Content, out.Data.Pages)
		}
	}
}
