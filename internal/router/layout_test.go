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

// seedLayout stores one upload's layout object for a Document.
func (c *server) seedLayout(t *testing.T, documentID, layout string) {
	t.Helper()
	key := file.LayoutKey(uuid.MustParse(documentID), c.documentUploadID(t, documentID))
	c.files.SeedObject(key, []byte(layout), time.Now())
}

func TestAReaderGetsTheLayoutInlineWithItsGuards(t *testing.T) {
	c := newServer(t, "alice")
	id := c.uploaded("alice", upFile("report.pdf", "source bytes"))
	const layout = `[{"start":0,"end":11,"page":1,"bbox":{"l":10,"t":20,"r":110,"b":40,"coord_origin":"TOPLEFT"}}]`
	c.seedLayout(t, id, layout)

	rec := get(t, c.h, "/documents/"+id+"/layout", c.key("alice"))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET layout = %d %s, want 200", rec.Code, rec.Body)
	}
	if got := rec.Body.String(); got != layout {
		t.Errorf("body = %q, want the stored layout %q", got, layout)
	}
	for header, want := range map[string]string{
		"Content-Type":            file.LayoutContentType,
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
}

func TestAPrincipalOffTheAccessListGetsTheSame404ForLayout(t *testing.T) {
	c := newServer(t, "alice", "bob")
	id := c.uploaded("alice", upFile("mat.pdf", "restricted"))
	c.seedLayout(t, id, `[{"start":0,"end":4,"page":1,"bbox":{"l":0,"t":0,"r":1,"b":1,"coord_origin":"TOPLEFT"}}]`)

	denied := get(t, c.h, "/documents/"+id+"/layout", c.key("bob"))
	missing := get(t, c.h, "/documents/00000000-0000-0000-0000-000000000000/layout", c.key("bob"))
	malformed := get(t, c.h, "/documents/not-a-uuid/layout", c.key("bob"))
	for name, rec := range map[string]int{"denied": denied.Code, "missing": missing.Code, "malformed": malformed.Code} {
		if rec != http.StatusNotFound {
			t.Errorf("%s = %d, want 404", name, rec)
		}
	}
	if denied.Body.String() != missing.Body.String() {
		t.Errorf("denied body %s differs from missing body %s", denied.Body, missing.Body)
	}
	if strings.Contains(denied.Body.String(), "coord_origin") {
		t.Errorf("denied body leaks the layout: %s", denied.Body)
	}
	fileMalformed := get(t, c.h, "/documents/not-a-uuid/file", c.key("bob"))
	if malformed.Body.String() != fileMalformed.Body.String() {
		t.Errorf("malformed layout body %s differs from malformed file body %s", malformed.Body, fileMalformed.Body)
	}
}

func TestADocumentWithNoStoredLayoutAnswers404(t *testing.T) {
	c := newServer(t, "alice")
	id := c.uploaded("alice", upFile("report.pdf", "source bytes"))

	rec := get(t, c.h, "/documents/"+id+"/layout", c.key("alice"))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("GET layout = %d %s, want 404", rec.Code, rec.Body)
	}
	e := decode(t, rec)
	want := apperrors.NewLayoutNotStoredError()
	if e.Success || e.Error == nil || e.Error.Code != int(want.Code) || e.Error.Message != want.Message {
		t.Errorf("404 body = %s, want the not-found code with %q", rec.Body, want.Message)
	}
}

func TestLayoutNeedsAKey(t *testing.T) {
	c := newServer(t, "alice")
	id := c.uploaded("alice", upFile("a.pdf", "x"))
	if rec := get(t, c.h, "/documents/"+id+"/layout", ""); rec.Code != http.StatusUnauthorized {
		t.Errorf("GET layout without a key = %d, want 401", rec.Code)
	}
}
