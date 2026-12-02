//go:build integration && !hftokenizers

package integration

import (
	"encoding/json"
	"io"
	"net/http"
	"testing"

	"github.com/phongnd2802/trelis/internal/types"
)

// TestVersionReportsTheEstimateTokenizer checks that a build without the
// hftokenizers tag says so in GET /version, with no digest.
func TestVersionReportsTheEstimateTokenizer(t *testing.T) {
	tr := start(t)
	alice := tr.principalKey(t, "alice")

	resp := tr.get(t, "/version", alice)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /version = %d, want 200", resp.StatusCode)
	}
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read GET /version body: %v", err)
	}
	var envelope struct {
		Data types.VersionInfo `json:"data"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil {
		t.Fatalf("decode GET /version: %v", err)
	}
	if got := envelope.Data.Tokenizer.Name; got != "estimate" {
		t.Errorf("tokenizer.name = %q, want estimate", got)
	}
	if got := envelope.Data.Tokenizer.SHA256; got != "" {
		t.Errorf("tokenizer.sha256 = %q, want none for the estimate", got)
	}
}
