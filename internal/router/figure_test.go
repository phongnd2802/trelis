package router

import (
	"context"
	"fmt"
	"mime"
	"net/http"
	"strconv"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/phongnd2802/trelis/internal/application/repository"
	"github.com/phongnd2802/trelis/internal/application/service/file"
	"github.com/phongnd2802/trelis/internal/types"
)

// seedFigure stores one Figure row and its object for documentID, and returns
// its ID.
func (c *server) seedFigure(t *testing.T, documentID string, seq int, content []byte,
	mediaType, ext string,
) string {
	t.Helper()
	docID := uuid.MustParse(documentID)
	uploadID := c.documentUploadID(t, documentID)
	figure := &types.Figure{
		ID:         uuid.NewSHA1(uploadID, []byte(strconv.Itoa(seq))),
		DocumentID: docID,
		UploadID:   uploadID,
		Seq:        seq,
		MediaType:  mediaType,
		ObjectKey:  file.FigureKey(docID, uploadID, seq, ext),
		Alt:        "chart",
		Section:    "Results",
		SizeBytes:  int64(len(content)),
	}
	if err := c.store.ExecTx(c.ctx, func(ctx context.Context) error {
		return repository.NewFigureRepository(c.store).ReplaceFigures(ctx, docID, uploadID, []*types.Figure{figure})
	}); err != nil {
		t.Fatalf("seed the Figure: %v", err)
	}
	if err := c.files.PutObject(c.ctx, figure.ObjectKey, content, mediaType); err != nil {
		t.Fatalf("store the Figure object: %v", err)
	}
	return figure.ID.String()
}

func TestAFigureOfAReadableDocumentIsServedInlineWithItsGuards(t *testing.T) {
	c := newServer(t, "alice")
	id := c.uploaded("alice", upFile("report.txt", "text"))
	content := []byte("png bytes")
	figureID := c.seedFigure(t, id, 1, content, "image/png", "png")

	rec := get(t, c.h, "/documents/"+id+"/figures/"+figureID, c.key("alice"))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET figure = %d %s, want 200", rec.Code, rec.Body)
	}
	if got := rec.Body.String(); got != string(content) {
		t.Errorf("body = %q, want the stored bytes %q", got, content)
	}
	disp, params, err := mime.ParseMediaType(rec.Header().Get("Content-Disposition"))
	if err != nil || disp != "inline" || len(params) != 0 {
		t.Errorf("Content-Disposition = %q (%v), want inline", rec.Header().Get("Content-Disposition"), err)
	}
	for header, want := range map[string]string{
		"Content-Type":            "image/png",
		"Content-Length":          fmt.Sprint(len(content)),
		"X-Content-Type-Options":  "nosniff",
		"Content-Security-Policy": "sandbox",
		"Cache-Control":           "private, no-store",
	} {
		if got := rec.Header().Get(header); got != want {
			t.Errorf("%s = %q, want %q", header, got, want)
		}
	}
}

func TestAnSVGFigureIsAnAttachment(t *testing.T) {
	c := newServer(t, "alice")
	id := c.uploaded("alice", upFile("report.txt", "text"))
	content := []byte(`<svg xmlns="http://www.w3.org/2000/svg"></svg>`)
	figureID := c.seedFigure(t, id, 2, content, "image/svg+xml", "svg")

	rec := get(t, c.h, "/documents/"+id+"/figures/"+figureID, c.key("alice"))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET svg figure = %d %s, want 200", rec.Code, rec.Body)
	}
	disp, params, err := mime.ParseMediaType(rec.Header().Get("Content-Disposition"))
	if err != nil || disp != "attachment" || params["filename"] != "figure-2.svg" {
		t.Errorf("Content-Disposition = %q (%v), want attachment named figure-2.svg",
			rec.Header().Get("Content-Disposition"), err)
	}
	if got := rec.Header().Get("Content-Type"); got != "image/svg+xml" {
		t.Errorf("Content-Type = %q, want the stored image/svg+xml", got)
	}
	for header, want := range map[string]string{
		"X-Content-Type-Options":  "nosniff",
		"Content-Security-Policy": "sandbox",
		"Cache-Control":           "private, no-store",
	} {
		if got := rec.Header().Get(header); got != want {
			t.Errorf("%s = %q, want %q", header, got, want)
		}
	}
}

func TestAFigureMissIsTheSame404AsAnUnknownID(t *testing.T) {
	c := newServer(t, "alice", "bob")
	id := c.uploaded("alice", upFile("luong.txt", "Bảng lương 2024"))
	figureID := c.seedFigure(t, id, 1, []byte("png bytes"), "image/png", "png")

	denied := get(t, c.h, "/documents/"+id+"/figures/"+figureID, c.key("bob"))
	unknown := get(t, c.h, "/documents/"+id+"/figures/"+uuid.NewString(), c.key("alice"))
	malformed := get(t, c.h, "/documents/"+id+"/figures/not-a-uuid", c.key("alice"))
	malformedDocument := get(t, c.h, "/documents/not-a-uuid/figures/"+figureID, c.key("alice"))
	for name, rec := range map[string]int{
		"denied": denied.Code, "unknown": unknown.Code, "malformed": malformed.Code,
		"malformed document": malformedDocument.Code,
	} {
		if rec != http.StatusNotFound {
			t.Errorf("%s = %d, want 404", name, rec)
		}
	}
	want := unknown.Body.String()
	for name, rec := range map[string]string{
		"denied": denied.Body.String(), "malformed": malformed.Body.String(),
		"malformed document": malformedDocument.Body.String(),
	} {
		if rec != want {
			t.Errorf("%s body %s differs from the unknown Figure's %s, which reveals existence", name, rec, want)
		}
	}
	if strings.Contains(denied.Body.String(), "Bảng") || strings.Contains(denied.Body.String(), "luong") {
		t.Errorf("denied body leaks the Document: %s", denied.Body)
	}
}

func TestAFigureOfAnotherDocumentIs404(t *testing.T) {
	c := newServer(t, "alice")
	first := c.uploaded("alice", upFile("first.txt", "first"))
	second := c.uploaded("alice", upFile("second.txt", "second"))
	figureID := c.seedFigure(t, second, 1, []byte("png bytes"), "image/png", "png")

	rec := get(t, c.h, "/documents/"+first+"/figures/"+figureID, c.key("alice"))
	if rec.Code != http.StatusNotFound {
		t.Errorf("GET another Document's Figure = %d %s, want 404", rec.Code, rec.Body)
	}
}

func TestAFigureNeedsAKey(t *testing.T) {
	c := newServer(t, "alice")
	id := c.uploaded("alice", upFile("a.txt", "x"))
	figureID := c.seedFigure(t, id, 1, []byte("png bytes"), "image/png", "png")

	if rec := get(t, c.h, "/documents/"+id+"/figures/"+figureID, ""); rec.Code != http.StatusUnauthorized {
		t.Errorf("GET figure without a key = %d, want 401", rec.Code)
	}
}
