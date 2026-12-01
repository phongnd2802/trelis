//go:build integration

package integration

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/jackc/pgx/v5"
)

// doclingSubmissions counts the conversions a fake docling-serve received and
// records whether each submission asked for force_ocr.
type doclingSubmissions struct {
	count    atomic.Int32
	mu       sync.Mutex
	forceOCR []bool
}

// Count is how many conversions were submitted.
func (s *doclingSubmissions) Count() int { return int(s.count.Load()) }

// ForcedOCR is whether each submission asked for force_ocr, in order.
func (s *doclingSubmissions) ForcedOCR() []bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]bool(nil), s.forceOCR...)
}

// record counts one submission and its force_ocr value.
func (s *doclingSubmissions) record(forceOCR bool) {
	s.count.Add(1)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.forceOCR = append(s.forceOCR, forceOCR)
}

// fakeDoclingServe is a docling-serve serving one successful async
// conversion of a one-page document, and recording the submissions it got.
func fakeDoclingServe(t *testing.T) (*httptest.Server, *doclingSubmissions) {
	t.Helper()
	return fakeDoclingServeMarkdown(t, "# Scanned invoice\n\nThe total is 42.\n")
}

// fakeDoclingServeMarkdown is fakeDoclingServe serving markdown as the
// conversion's Markdown, so a test can cover a successful conversion that OCR
// found no text in.
func fakeDoclingServeMarkdown(t *testing.T, markdown string) (*httptest.Server, *doclingSubmissions) {
	t.Helper()
	submissions := &doclingSubmissions{}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/convert/file/async", func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseMultipartForm(32 << 20); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		submissions.record(r.FormValue("force_ocr") == "true")
		writeFakeJSON(w, map[string]any{"task_id": "task-1", "task_status": "pending"})
	})
	mux.HandleFunc("GET /v1/status/poll/task-1", func(w http.ResponseWriter, _ *http.Request) {
		writeFakeJSON(w, map[string]any{"task_id": "task-1", "task_status": "success"})
	})
	mux.HandleFunc("GET /v1/result/task-1", func(w http.ResponseWriter, _ *http.Request) {
		writeFakeJSON(w, map[string]any{
			"document": map[string]any{
				"md_content": markdown,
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
	return srv, submissions
}

func writeFakeJSON(w http.ResponseWriter, value any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(value)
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
