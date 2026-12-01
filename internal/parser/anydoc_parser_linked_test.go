//go:build anydoc && cgo

package parser

import (
	"context"
	"errors"
	"os"
	"testing"

	"github.com/phongnd2802/trelis/internal/types"
)

// TestAnydocReportsAnImageOnlyPDFNeedsConversion runs the linked engine on a
// one-page PDF that is only an image. Anydoc reports its own error for a file
// with no extractable text rather than empty Markdown, so the reason here is
// anydoc_error; the scanned reason covers a PDF anydoc reads with too few
// characters per page, which the fallback tests exercise with a fake engine
// and a real pdfcpu page count. Either way the file reaches Docling.
func TestAnydocReportsAnImageOnlyPDFNeedsConversion(t *testing.T) {
	content, err := os.ReadFile("docling/testdata/scanned.pdf")
	if err != nil {
		t.Fatalf("read the scanned fixture: %v", err)
	}
	parser := NewAnydocParser(false, 50)
	_, err = parser.Parse(context.Background(), &types.ParseRequest{
		FileContent: content,
		FileName:    "scanned.pdf",
		FileType:    "pdf",
	})
	var needs *types.NeedsConversionError
	if !errors.As(err, &needs) {
		t.Fatalf("Parse = %v, want a *types.NeedsConversionError for an image-only PDF", err)
	}
	if needs.Reason != types.ConversionReasonAnydocError {
		t.Errorf("reason = %q, want %q for the engine's own error", needs.Reason, types.ConversionReasonAnydocError)
	}
}
