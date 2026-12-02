//go:build !hftokenizers || !cgo

package tokenizer

import (
	"testing"

	"github.com/phongnd2802/trelis/internal/config"
)

func TestLoadWithoutTheTagReturnsTheEstimate(t *testing.T) {
	tok, info, err := Load(config.Tokenizer{Name: "unused", Path: "/no/such/file", SHA256: "x"})
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if info.Name != EstimateName || info.SHA256 != "" {
		t.Errorf("Info = %+v, want only the estimate name", info)
	}
	if got := tok.Count("The quick brown fox"); got < 1 {
		t.Errorf("estimate count = %d, want at least 1", got)
	}
}
