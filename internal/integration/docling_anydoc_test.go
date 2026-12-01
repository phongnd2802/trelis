//go:build integration && anydoc

package integration

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/jackc/pgx/v5"
)

// fakeDoclingServe is a docling-serve serving one successful async
// conversion of a one-page document, and counting the submissions it got.
func fakeDoclingServe(t *testing.T) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var submissions atomic.Int32
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/convert/file/async", func(w http.ResponseWriter, _ *http.Request) {
		submissions.Add(1)
		writeFakeJSON(w, map[string]any{"task_id": "task-1", "task_status": "pending"})
	})
	mux.HandleFunc("GET /v1/status/poll/task-1", func(w http.ResponseWriter, _ *http.Request) {
		writeFakeJSON(w, map[string]any{"task_id": "task-1", "task_status": "success"})
	})
	mux.HandleFunc("GET /v1/result/task-1", func(w http.ResponseWriter, _ *http.Request) {
		writeFakeJSON(w, map[string]any{
			"document": map[string]any{
				"md_content": "# Scanned invoice\n\nThe total is 42.\n",
				"json_content": map[string]any{
					"body": map[string]any{"children": []any{
						map[string]any{"$ref": "#/texts/0"},
						map[string]any{"$ref": "#/texts/1"},
					}},
					"texts": []any{
						map[string]any{
							"label": "title", "text": "Scanned invoice",
							"prov": []any{map[string]any{
								"page_no": 1,
								"bbox":    map[string]any{"l": 10, "t": 20, "r": 300, "b": 50, "coord_origin": "TOPLEFT"},
							}},
						},
						map[string]any{
							"label": "text", "text": "The total is 42.",
							"prov": []any{map[string]any{
								"page_no": 1,
								"bbox":    map[string]any{"l": 10, "t": 60, "r": 300, "b": 80, "coord_origin": "TOPLEFT"},
							}},
						},
					},
				},
			},
			"status": "success",
			"errors": []any{},
		})
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv, &submissions
}

func writeFakeJSON(w http.ResponseWriter, value any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(value)
}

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
	if submissions.Load() == 0 {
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

// chunkPages returns this Trelis's stored Chunk IDs and page numbers for a
// Document, read straight from Postgres, in seq order.
func (tr *trelis) chunkPages(t *testing.T, documentID string) map[string][]int {
	t.Helper()
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, fmt.Sprintf("postgres://%s:%s@%s:%s/%s?sslmode=disable",
		pgUser, pgPassword, deps.pg.host, deps.pg.port, tr.dbname))
	if err != nil {
		t.Fatalf("connect to database %s: %v", tr.dbname, err)
	}
	defer func() { _ = conn.Close(ctx) }()
	rows, err := conn.Query(ctx, "SELECT id, pages FROM chunks WHERE document_id = $1 ORDER BY seq", documentID)
	if err != nil {
		t.Fatalf("select pages of %s: %v", documentID, err)
	}
	defer rows.Close()
	pages := map[string][]int{}
	for rows.Next() {
		var id string
		var stored []int32
		if err := rows.Scan(&id, &stored); err != nil {
			t.Fatal(err)
		}
		numbers := make([]int, len(stored))
		for i, page := range stored {
			numbers[i] = int(page)
		}
		pages[id] = numbers
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return pages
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
	if submissions.Load() == 0 {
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
