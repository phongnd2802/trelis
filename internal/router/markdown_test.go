package router

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/phongnd2802/trelis/internal/application/service/file"
	apperrors "github.com/phongnd2802/trelis/internal/errors"
)

// seedMarkdown stores one upload's parsed Markdown object for a Document.
func (c *server) seedMarkdown(t *testing.T, documentID, markdown string) {
	t.Helper()
	key := file.MarkdownKey(uuid.MustParse(documentID), c.documentUploadID(t, documentID))
	c.files.SeedObject(key, []byte(markdown), time.Now())
}

func TestAReaderGetsTheParsedMarkdownInlineWithItsGuards(t *testing.T) {
	c := newServer(t, "alice")
	id := c.uploaded("alice", upFile("report.txt", "source bytes"))
	const markdown = "# Quarterly report\n\nWidgets shipped on time.\n"
	c.seedMarkdown(t, id, markdown)

	rec := get(t, c.h, "/documents/"+id+"/markdown", c.key("alice"))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET markdown = %d %s, want 200", rec.Code, rec.Body)
	}
	if got := rec.Body.String(); got != markdown {
		t.Errorf("body = %q, want the stored parsed Markdown %q", got, markdown)
	}
	for header, want := range map[string]string{
		"Content-Type":            file.MarkdownContentType,
		"X-Content-Type-Options":  "nosniff",
		"Content-Security-Policy": "sandbox",
		"Cache-Control":           "private, no-store",
	} {
		if got := rec.Header().Get(header); got != want {
			t.Errorf("%s = %q, want %q", header, got, want)
		}
	}
	if got := rec.Header().Get("Content-Disposition"); got != "" {
		t.Errorf("Content-Disposition = %q, want none for an inline answer", got)
	}
	if got := rec.Header().Get("Content-Length"); got != "" {
		t.Errorf("Content-Length = %q, want none the handler did not know", got)
	}
}

func TestAPrincipalOffTheAccessListGetsTheSame404ForMarkdown(t *testing.T) {
	c := newServer(t, "alice", "bob")
	id := c.uploaded("alice", upFile("mat.txt", "restricted"))
	const markdown = "# secret\n"
	c.seedMarkdown(t, id, markdown)

	denied := get(t, c.h, "/documents/"+id+"/markdown", c.key("bob"))
	missing := get(t, c.h, "/documents/00000000-0000-0000-0000-000000000000/markdown", c.key("bob"))
	malformed := get(t, c.h, "/documents/not-a-uuid/markdown", c.key("bob"))
	for name, rec := range map[string]int{"denied": denied.Code, "missing": missing.Code, "malformed": malformed.Code} {
		if rec != http.StatusNotFound {
			t.Errorf("%s = %d, want 404", name, rec)
		}
	}
	if denied.Body.String() != missing.Body.String() {
		t.Errorf("denied body %s differs from missing body %s", denied.Body, missing.Body)
	}
	if strings.Contains(denied.Body.String(), "secret") {
		t.Errorf("denied body leaks the Markdown: %s", denied.Body)
	}
	fileMalformed := get(t, c.h, "/documents/not-a-uuid/file", c.key("bob"))
	if malformed.Body.String() != fileMalformed.Body.String() {
		t.Errorf("malformed markdown body %s differs from malformed file body %s", malformed.Body, fileMalformed.Body)
	}
}

func TestADocumentWithNoStoredMarkdownAnswers404(t *testing.T) {
	c := newServer(t, "alice")
	id := c.uploaded("alice", upFile("report.txt", "source bytes"))

	rec := get(t, c.h, "/documents/"+id+"/markdown", c.key("alice"))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("GET markdown = %d %s, want 404", rec.Code, rec.Body)
	}
	e := decode(t, rec)
	want := apperrors.NewMarkdownNotStoredError()
	if e.Success || e.Error == nil || e.Error.Code != int(want.Code) || e.Error.Message != want.Message {
		t.Errorf("404 body = %s, want the not-found code with %q", rec.Body, want.Message)
	}
}

func TestMarkdownNeedsAKey(t *testing.T) {
	c := newServer(t, "alice")
	id := c.uploaded("alice", upFile("a.txt", "x"))
	if rec := get(t, c.h, "/documents/"+id+"/markdown", ""); rec.Code != http.StatusUnauthorized {
		t.Errorf("GET markdown without a key = %d, want 401", rec.Code)
	}
}
