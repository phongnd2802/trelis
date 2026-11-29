//go:build integration

package integration

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
)

// accessContent is the one Chunk both access tests retrieve by.
const accessContent = "who won the 2024 election? The election was won by Alice.\n"

// put sends PUT path with body as JSON and key as the bearer token.
func (tr *trelis) put(t *testing.T, path, key string, body any) *http.Response {
	t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequest(http.MethodPut, tr.url+path, bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("PUT %s: %v", path, err)
	}
	t.Cleanup(func() { _ = resp.Body.Close() })
	return resp
}

// deleteRequest sends DELETE path with key as the bearer token.
func (tr *trelis) deleteRequest(t *testing.T, path, key string) *http.Response {
	t.Helper()
	req, err := http.NewRequest(http.MethodDelete, tr.url+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("DELETE %s: %v", path, err)
	}
	t.Cleanup(func() { _ = resp.Body.Close() })
	return resp
}

// operatorKey creates an operator Principal with one API key and returns the
// key.
func (tr *trelis) operatorKey(t *testing.T, name string) string {
	t.Helper()
	tr.admin(t, "principal", "create", "--operator", name)
	_, key, ok := strings.Cut(tr.admin(t, "key", "create", name), "\t")
	if !ok {
		t.Fatalf("key create for %s printed no key", name)
	}
	return key
}

func TestRevokingAccessHidesTheDocumentFromTheNextRetrieval(t *testing.T) {
	tr := start(t)
	alice := tr.principalKey(t, "alice")
	bob := tr.principalKey(t, "bob")
	id := tr.uploadBytesWithFields(t, alice, "luat.txt", []byte(accessContent),
		map[string]string{"principals": "bob"})
	if d := tr.waitForIngest(t, alice, id); d.ParseStatus != "completed" {
		t.Fatalf("Document %s = %q %q, want completed", id, d.ParseStatus, d.ParseError)
	}

	got := tr.retrieve(t, bob, retrieveQuery, "bm25", 10)
	if len(got.Data.Results) == 0 || got.Data.Results[0].DocumentID != id {
		t.Fatalf("bob's first retrieval = %+v, want a Chunk of %s", got.Data.Results, id)
	}
	chunkID := got.Data.Results[0].ChunkID

	resp := tr.put(t, "/documents/"+id+"/access_list", alice, map[string]any{
		"principals": []string{}, "groups": []string{},
	})
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("PUT access list = %d %s, want 200", resp.StatusCode, body)
	}
	var updated struct {
		Data struct {
			AccessList struct {
				Principals []string `json:"principals"`
				Groups     []string `json:"groups"`
			} `json:"access_list"`
		} `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&updated); err != nil {
		t.Fatalf("decode the replaced Document: %v", err)
	}
	if !slices.Equal(updated.Data.AccessList.Principals, []string{"alice"}) ||
		len(updated.Data.AccessList.Groups) != 0 {
		t.Errorf("access_list = %+v, want only alice", updated.Data.AccessList)
	}

	// The revocation takes effect on every next request, with no cache in
	// between.
	if got := tr.retrieve(t, bob, retrieveQuery, "bm25", 10); len(got.Data.Results) != 0 {
		t.Errorf("bob's retrieval after the revocation = %+v, want nothing", got.Data.Results)
	}
	for _, path := range []string{"/documents/" + id, "/chunks/" + chunkID, "/documents/" + id + "/file"} {
		if resp := tr.get(t, path, bob); resp.StatusCode != http.StatusNotFound {
			t.Errorf("bob GET %s = %d, want 404", path, resp.StatusCode)
		}
	}
	if got := tr.retrieve(t, alice, retrieveQuery, "bm25", 10); len(got.Data.Results) == 0 {
		t.Error("alice's own retrieval after the change is empty")
	}
}

func TestAddingAPrincipalToAGroupGrantsAccessToTheDocumentsSharedWithIt(t *testing.T) {
	tr := start(t)
	alice := tr.principalKey(t, "alice")
	carol := tr.principalKey(t, "carol")
	root := tr.operatorKey(t, "root")
	tr.admin(t, "group", "create", "tax")
	id := tr.uploadBytesWithFields(t, alice, "luat.txt", []byte(accessContent),
		map[string]string{"groups": "tax"})
	if d := tr.waitForIngest(t, alice, id); d.ParseStatus != "completed" {
		t.Fatalf("Document %s = %q %q, want completed", id, d.ParseStatus, d.ParseError)
	}

	if got := tr.retrieve(t, carol, retrieveQuery, "bm25", 10); len(got.Data.Results) != 0 {
		t.Fatalf("carol before the add = %+v, want nothing", got.Data.Results)
	}
	resp := tr.post(t, "/groups/tax/members", root, map[string]string{"principal": "carol"})
	if resp.StatusCode != http.StatusNoContent {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("POST group member = %d %s, want 204", resp.StatusCode, body)
	}
	if got := tr.retrieve(t, carol, retrieveQuery, "bm25", 10); len(got.Data.Results) == 0 ||
		got.Data.Results[0].DocumentID != id {
		t.Errorf("carol after the add = %+v, want a Chunk of %s", got.Data.Results, id)
	}

	resp = tr.deleteRequest(t, "/groups/tax/members/carol", root)
	if resp.StatusCode != http.StatusNoContent {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("DELETE group member = %d %s, want 204", resp.StatusCode, body)
	}
	if got := tr.retrieve(t, carol, retrieveQuery, "bm25", 10); len(got.Data.Results) != 0 {
		t.Errorf("carol after the remove = %+v, want nothing", got.Data.Results)
	}
}
