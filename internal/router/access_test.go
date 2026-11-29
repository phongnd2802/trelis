package router

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/phongnd2802/trelis/internal/errors"
)

// putAccessList sends PUT /documents/{id}/access_list with body as the named
// Principal.
func (c *server) putAccessList(as, id, body string) *httptest.ResponseRecorder {
	c.t.Helper()
	req := httptest.NewRequest(http.MethodPut, "/documents/"+id+"/access_list", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", c.key(as))
	rec := httptest.NewRecorder()
	c.h.ServeHTTP(rec, req)
	return rec
}

// addGroupMember sends POST /groups/{group}/members as the named Principal.
func (c *server) addGroupMember(as, group, principal string) *httptest.ResponseRecorder {
	c.t.Helper()
	return c.postGroupMember(as, http.MethodPost, "/groups/"+group+"/members",
		`{"principal":`+strconv.Quote(principal)+`}`)
}

// removeGroupMember sends DELETE /groups/{group}/members/{principal} as the
// named Principal.
func (c *server) removeGroupMember(as, group, principal string) *httptest.ResponseRecorder {
	c.t.Helper()
	return c.postGroupMember(as, http.MethodDelete, "/groups/"+group+"/members/"+principal, "")
}

// postGroupMember sends one membership request.
func (c *server) postGroupMember(as, method, path, body string) *httptest.ResponseRecorder {
	c.t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", c.key(as))
	rec := httptest.NewRecorder()
	c.h.ServeHTTP(rec, req)
	return rec
}

// errorCode returns the AppError code of a failed response, failing unless
// the body is the handler's error envelope.
func errorCode(t *testing.T, rec *httptest.ResponseRecorder) errors.ErrorCode {
	t.Helper()
	e := decode(t, rec)
	if e.Error == nil {
		t.Fatalf("body %s is not an error envelope", rec.Body)
	}
	return errors.ErrorCode(e.Error.Code)
}

func TestTheOwnerReplacesTheAccessListAndStaysOnIt(t *testing.T) {
	c := newServer(t, "alice", "bob", "carol", "dave")
	c.group("tax", "carol", "dave")
	c.group("legal")
	id := c.uploaded("alice", upFile("luat.txt", "Điều 1. Phạm vi"),
		principals("bob"), groups("tax"))

	rec := c.putAccessList("alice", id, `{"principals":["bob","carol","bob"],"groups":["legal"]}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT access list = %d %s, want 200", rec.Code, rec.Body)
	}
	doc := decodeDoc(t, rec)
	if doc.AccessList == nil {
		t.Fatalf("body = %s, want the Document with its access_list", rec.Body)
	}
	if doc.AccessList.Everyone {
		t.Error("everyone = true, want false when the body leaves it out")
	}
	if want := []string{"alice", "bob", "carol"}; !slices.Equal(doc.AccessList.Principals, want) {
		t.Errorf("principals = %v, want %v", doc.AccessList.Principals, want)
	}
	if want := []string{"legal"}; !slices.Equal(doc.AccessList.Groups, want) {
		t.Errorf("groups = %v, want %v", doc.AccessList.Groups, want)
	}

	// The replacement takes effect on the very next request: carol is a
	// direct reader now, dave lost the tax grant and bob stays on the list.
	for who, want := range map[string]int{
		"alice": http.StatusOK, "bob": http.StatusOK, "carol": http.StatusOK, "dave": http.StatusNotFound,
	} {
		if rec := get(t, c.h, "/documents/"+id, c.key(who)); rec.Code != want {
			t.Errorf("%s GET after the replacement = %d %s, want %d", who, rec.Code, rec.Body, want)
		}
	}

	// The body need not name the owner; they stay on the list.
	rec = c.putAccessList("alice", id, `{"principals":[],"groups":[]}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT empty access list = %d %s, want 200", rec.Code, rec.Body)
	}
	if doc = decodeDoc(t, rec); doc.AccessList == nil ||
		!slices.Equal(doc.AccessList.Principals, []string{"alice"}) || len(doc.AccessList.Groups) != 0 {
		t.Errorf("access_list after empty lists = %+v, want only alice", doc.AccessList)
	}

	// Naming the owner in the body does not list them twice.
	rec = c.putAccessList("alice", id, `{"principals":["alice"],"groups":[]}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT access list naming the owner = %d %s, want 200", rec.Code, rec.Body)
	}
	if doc = decodeDoc(t, rec); doc.AccessList == nil ||
		!slices.Equal(doc.AccessList.Principals, []string{"alice"}) || len(doc.AccessList.Groups) != 0 {
		t.Errorf("access_list after naming the owner = %+v, want alice once", doc.AccessList)
	}
	storedRec := get(t, c.h, "/documents/"+id, c.key("alice"))
	if storedRec.Code != http.StatusOK {
		t.Fatalf("GET after naming the owner = %d %s, want 200", storedRec.Code, storedRec.Body)
	}
	if stored := decodeDoc(t, storedRec); stored.AccessList == nil ||
		!slices.Equal(stored.AccessList.Principals, []string{"alice"}) || len(stored.AccessList.Groups) != 0 {
		t.Errorf("stored access_list after naming the owner = %+v, want alice once", stored.AccessList)
	}
}

func TestTheOwnerAddsAndRemovesEveryone(t *testing.T) {
	c := newServer(t, "alice", "bob", "carol")
	id := c.uploaded("alice", upFile("luat.txt", "Điều 1. Phạm vi"), principals("bob"))
	if rec := get(t, c.h, "/documents/"+id, c.key("carol")); rec.Code != http.StatusNotFound {
		t.Fatalf("carol before everyone = %d %s, want 404", rec.Code, rec.Body)
	}

	rec := c.putAccessList("alice", id, `{"principals":[],"groups":[],"everyone":true}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT everyone=true = %d %s, want 200", rec.Code, rec.Body)
	}
	doc := decodeDoc(t, rec)
	if doc.AccessList == nil || !doc.AccessList.Everyone ||
		!slices.Equal(doc.AccessList.Principals, []string{"alice"}) || len(doc.AccessList.Groups) != 0 {
		t.Errorf("access_list = %+v, want only alice and everyone true", doc.AccessList)
	}

	// The change takes effect on the very next request, for a Principal on
	// no list, while only the owner sees the Access List.
	for _, who := range []string{"bob", "carol"} {
		got := get(t, c.h, "/documents/"+id, c.key(who))
		if got.Code != http.StatusOK {
			t.Errorf("%s GET after everyone true = %d %s, want 200", who, got.Code, got.Body)
			continue
		}
		if list := decodeDoc(t, got).AccessList; list != nil {
			t.Errorf("%s sees access list %+v, want none", who, list)
		}
	}
	if got := get(t, c.h, "/documents/"+id, c.key("alice")); got.Code != http.StatusOK {
		t.Errorf("alice GET after everyone true = %d %s, want 200", got.Code, got.Body)
	} else if list := decodeDoc(t, got).AccessList; list == nil || !list.Everyone {
		t.Errorf("stored access_list = %+v, want everyone true", list)
	}

	rec = c.putAccessList("alice", id, `{"principals":[],"groups":[],"everyone":false}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT everyone=false = %d %s, want 200", rec.Code, rec.Body)
	}
	if doc = decodeDoc(t, rec); doc.AccessList == nil || doc.AccessList.Everyone {
		t.Errorf("access_list after everyone false = %+v, want everyone false", doc.AccessList)
	}
	for _, who := range []string{"bob", "carol"} {
		if got := get(t, c.h, "/documents/"+id, c.key(who)); got.Code != http.StatusNotFound {
			t.Errorf("%s GET after everyone false = %d %s, want 404", who, got.Code, got.Body)
		}
	}
	if got := get(t, c.h, "/documents/"+id, c.key("alice")); got.Code != http.StatusOK {
		t.Errorf("alice GET after everyone false = %d %s, want 200", got.Code, got.Body)
	}
}

func TestReplacingTheAccessListAnswersEveryRefusal(t *testing.T) {
	c := newServer(t, "alice", "bob", "carol")
	id := c.uploaded("alice", upFile("luat.txt", "Điều 1. Phạm vi"), principals("bob"))

	for _, tc := range []struct {
		name string
		as   string
		id   string
		body string
		want int
		code errors.ErrorCode
	}{
		{"reader but not owner", "bob", id, `{"principals":[],"groups":[]}`, http.StatusForbidden, errors.ErrForbidden},
		{"cannot read the Document", "carol", id, `{"principals":[],"groups":[]}`, http.StatusNotFound, errors.ErrNotFound},
		{"no such Document", "alice", "0190d2a8-0000-7000-8000-00000000ffff", `{"principals":[],"groups":[]}`, http.StatusNotFound, errors.ErrNotFound},
		{"malformed Document ID", "alice", "not-a-uuid", `{"principals":[],"groups":[]}`, http.StatusBadRequest, errors.ErrBadRequest},
		{"malformed JSON", "alice", id, `{"principals":`, http.StatusBadRequest, errors.ErrBadRequest},
		{"no lists", "alice", id, `{}`, http.StatusBadRequest, errors.ErrBadRequest},
		{"missing groups", "alice", id, `{"principals":[]}`, http.StatusBadRequest, errors.ErrBadRequest},
		{"missing principals", "alice", id, `{"groups":[]}`, http.StatusBadRequest, errors.ErrBadRequest},
		{"unknown Principal", "alice", id, `{"principals":["ghost"],"groups":[]}`, http.StatusBadRequest, errors.ErrBadRequest},
		{"unknown Group", "alice", id, `{"principals":[],"groups":["nobody"]}`, http.StatusBadRequest, errors.ErrBadRequest},
		{"everyone is not a boolean", "alice", id, `{"principals":[],"groups":[],"everyone":"yes"}`, http.StatusBadRequest, errors.ErrValidation},
	} {
		rec := c.putAccessList(tc.as, tc.id, tc.body)
		if rec.Code != tc.want {
			t.Errorf("%s: status = %d %s, want %d", tc.name, rec.Code, rec.Body, tc.want)
			continue
		}
		if code := errorCode(t, rec); code != tc.code {
			t.Errorf("%s: code = %d, want %d", tc.name, code, tc.code)
		}
	}

	rec := c.putAccessList("alice", id, `{"principals":["`+strings.Repeat("a", 70<<10)+`"],"groups":[]}`)
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Errorf("body over 64 KiB = %d %s, want 413", rec.Code, rec.Body)
	}
	if rec := get(t, c.h, "/documents/"+id, ""); rec.Code != http.StatusUnauthorized {
		t.Errorf("no key = %d %s, want 401", rec.Code, rec.Body)
	}

	// Every refusal above left bob's grant alone.
	if rec := get(t, c.h, "/documents/"+id, c.key("bob")); rec.Code != http.StatusOK {
		t.Errorf("bob GET after refusals = %d, want 200", rec.Code)
	}
}

func TestOnlyAnOperatorChangesGroupMembership(t *testing.T) {
	c := newServer(t, "root", "alice", "bob")
	if err := c.principals.SetOperator(c.ctx, "root", true); err != nil {
		t.Fatalf("make root an operator: %v", err)
	}
	c.group("tax")

	// A non-operator gets 403 before either name is looked up.
	for _, rec := range []*httptest.ResponseRecorder{
		c.addGroupMember("alice", "nope", "ghost"),
		c.removeGroupMember("alice", "nope", "ghost"),
	} {
		if rec.Code != http.StatusForbidden {
			t.Errorf("non-operator membership = %d %s, want 403", rec.Code, rec.Body)
		}
	}
	// The body is not read before the operator check, so a malformed, empty
	// or oversized body is still the same 403.
	for _, tc := range []struct{ name, body string }{
		{"malformed body", `{"principal":`},
		{"empty body", ``},
		{"empty object", `{}`},
		{"body over 64 KiB", `{"principal":"` + strings.Repeat("a", 70<<10) + `"}`},
	} {
		if rec := c.postGroupMember("alice", http.MethodPost, "/groups/tax/members", tc.body); rec.Code != http.StatusForbidden {
			t.Errorf("non-operator with %s = %d %s, want 403", tc.name, rec.Code, rec.Body)
		}
	}

	for _, tc := range []struct {
		name string
		rec  *httptest.ResponseRecorder
		msg  string
	}{
		{"unknown Group", c.addGroupMember("root", "nope", "bob"), "nope"},
		{"unknown Principal", c.addGroupMember("root", "tax", "ghost"), "ghost"},
		{"unknown Group on remove", c.removeGroupMember("root", "nope", "bob"), "nope"},
		{"unknown Principal on remove", c.removeGroupMember("root", "tax", "ghost"), "ghost"},
	} {
		if tc.rec.Code != http.StatusNotFound {
			t.Errorf("%s: status = %d %s, want 404", tc.name, tc.rec.Code, tc.rec.Body)
			continue
		}
		e := decode(t, tc.rec)
		if e.Error == nil || !strings.Contains(e.Error.Message, tc.msg) {
			t.Errorf("%s: body = %s, want a message naming %q", tc.name, tc.rec.Body, tc.msg)
		}
	}

	for i := 0; i < 2; i++ {
		if rec := c.addGroupMember("root", "tax", "bob"); rec.Code != http.StatusNoContent {
			t.Errorf("add member #%d = %d %s, want 204", i+1, rec.Code, rec.Body)
		}
		if rec := c.removeGroupMember("root", "tax", "bob"); rec.Code != http.StatusNoContent {
			t.Errorf("remove member #%d = %d %s, want 204", i+1, rec.Code, rec.Body)
		}
	}

	// A non-operator still cannot remove a real member.
	if rec := c.addGroupMember("root", "tax", "bob"); rec.Code != http.StatusNoContent {
		t.Fatalf("operator add = %d %s, want 204", rec.Code, rec.Body)
	}
	if rec := c.removeGroupMember("alice", "tax", "bob"); rec.Code != http.StatusForbidden {
		t.Errorf("non-operator remove = %d %s, want 403", rec.Code, rec.Body)
	}

	for _, tc := range []struct {
		name string
		rec  *httptest.ResponseRecorder
	}{
		{"malformed JSON", c.postGroupMember("root", http.MethodPost, "/groups/tax/members", `{"principal":`)},
		{"missing principal", c.postGroupMember("root", http.MethodPost, "/groups/tax/members", `{}`)},
	} {
		if tc.rec.Code != http.StatusBadRequest {
			t.Errorf("%s: status = %d %s, want 400", tc.name, tc.rec.Code, tc.rec.Body)
		}
	}
	if rec := c.postGroupMember("root", http.MethodPost, "/groups/tax/members",
		`{"principal":"`+strings.Repeat("a", 70<<10)+`"}`); rec.Code != http.StatusRequestEntityTooLarge {
		t.Errorf("body over 64 KiB = %d %s, want 413", rec.Code, rec.Body)
	}
	if rec := c.addGroupMember("", "tax", "bob"); rec.Code != http.StatusUnauthorized {
		t.Errorf("POST without a key = %d %s, want 401", rec.Code, rec.Body)
	}
	if rec := c.removeGroupMember("", "tax", "bob"); rec.Code != http.StatusUnauthorized {
		t.Errorf("DELETE without a key = %d %s, want 401", rec.Code, rec.Body)
	}
	if rec := get(t, c.h, "/groups/tax/members/bob", c.key("root")); rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("GET membership route = %d, want 405", rec.Code)
	}
}

func TestMeReportsWhetherThePrincipalIsAnOperator(t *testing.T) {
	operator := alice
	operator.Operator = true
	h := newRouter(keyring{"trelis_alice": alice, "trelis_root": operator})
	for token, want := range map[string]bool{"trelis_alice": false, "trelis_root": true} {
		rec := get(t, h, "/me", "Bearer "+token)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET /me %s = %d %s, want 200", token, rec.Code, rec.Body)
		}
		var got struct {
			Operator *bool `json:"operator"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
			t.Fatalf("decode /me: %v", err)
		}
		if got.Operator == nil || *got.Operator != want {
			t.Errorf("/me for %s = %s, want operator %v", token, rec.Body, want)
		}
	}
}
