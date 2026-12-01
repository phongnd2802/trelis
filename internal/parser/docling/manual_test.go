//go:build docling

package docling

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"
)

// TestManualConvertAScannedPDF runs against a real docling-serve, which
// `make docling-manual` starts. It proves the async client, OCR and layout
// alignment against the pinned image, which no CI job pulls.
//
//	TRELIS_DOCLING_URL names the service; it defaults to the compose port.
func TestManualConvertAScannedPDF(t *testing.T) {
	baseURL := os.Getenv("TRELIS_DOCLING_URL")
	if baseURL == "" {
		baseURL = "http://localhost:5001"
	}
	content, err := os.ReadFile("testdata/scanned.pdf")
	if err != nil {
		t.Fatalf("read the scanned fixture: %v", err)
	}
	client, err := NewClient(Config{
		BaseURL:      baseURL,
		OCREngine:    "easyocr",
		OCRLang:      []string{"en"},
		PollInterval: 2 * time.Second,
	})
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	result, err := client.Convert(ctx, ConvertRequest{
		FileName: "scanned.pdf",
		Content:  content,
		ForceOCR: true,
	}, func() {})
	if err != nil {
		t.Fatalf("Convert against %s: %v", baseURL, err)
	}
	if !strings.Contains(strings.ToUpper(result.Markdown), "INVOICE") {
		t.Fatalf("Markdown = %q, want the OCR to read the fixture's INVOICE", result.Markdown)
	}
	entries, err := Align(result.Document, result.Markdown)
	if err != nil {
		t.Fatalf("Align: %v", err)
	}
	pageOnes := 0
	for _, entry := range entries {
		if entry.Page == 1 {
			pageOnes++
		}
	}
	if pageOnes == 0 {
		t.Errorf("layout entries = %+v, want at least one on page 1", entries)
	}
}
