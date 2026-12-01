package parser

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/phongnd2802/trelis/internal/parser/anydoc"
	"github.com/phongnd2802/trelis/internal/types"
)

// fakeAnydocReader is the conversion seam the fallback tests run without the
// anydoc binding: it returns one canned result or error.
type fakeAnydocReader struct {
	result *anydoc.Result
	err    error
}

func (f *fakeAnydocReader) convert([]byte, anydoc.Options) (*anydoc.Result, error) {
	return f.result, f.err
}

// fakePageCounter answers a fixed page count, or an error.
type fakePageCounter struct {
	pages int
	err   error
}

func (f *fakePageCounter) count(context.Context, []byte) (int, error) {
	return f.pages, f.err
}

// fallbackParser builds an AnydocParser over a fake conversion and page count.
func fallbackParser(result *anydoc.Result, err error, pages int, pageErr error) *AnydocParser {
	return &AnydocParser{
		minCharsPerPage: 50,
		convert:         (&fakeAnydocReader{result: result, err: err}).convert,
		pageCount:       (&fakePageCounter{pages: pages, err: pageErr}).count,
	}
}

// needsConversionOf runs Parse and reports the fallback reason, or "" when it
// parsed normally.
func needsConversionOf(t *testing.T, p *AnydocParser, fileType string, content []byte) (types.ConversionReason, error) {
	t.Helper()
	_, err := p.Parse(context.Background(), &types.ParseRequest{
		FileContent: content,
		FileName:    "source." + fileType,
		FileType:    fileType,
	})
	var needs *types.NeedsConversionError
	if errors.As(err, &needs) {
		return needs.Reason, err
	}
	return "", err
}

func TestAnydocFallbackOnAnAnydocErrorForTheTypesDoclingReads(t *testing.T) {
	for _, fileType := range []string{"pdf", "docx", "pptx", "xlsx"} {
		t.Run(fileType, func(t *testing.T) {
			p := fallbackParser(nil, errors.New("anydoc: malformed: bad table"), 1, nil)
			reason, err := needsConversionOf(t, p, fileType, []byte("bytes"))
			if reason != types.ConversionReasonAnydocError {
				t.Fatalf("fallback reason = %q (%v), want %q", reason, err, types.ConversionReasonAnydocError)
			}
			var needs *types.NeedsConversionError
			if !errors.As(err, &needs) {
				t.Fatalf("Parse error = %v, want *types.NeedsConversionError", err)
			}
			if strings.Contains(err.Error(), "source.") || strings.Contains(err.Error(), "bytes") {
				t.Errorf("error %q names the file or its content", err)
			}
		})
	}
}

func TestAnydocDoesNotFallBackForAnUnavailableBinding(t *testing.T) {
	err := fmt.Errorf("%w: no archive", anydoc.ErrUnavailable)
	p := fallbackParser(nil, err, 1, nil)
	if reason, got := needsConversionOf(t, p, "pdf", []byte("bytes")); reason != "" {
		t.Fatalf("fallback reason = %q (%v), want no fallback for an unavailable binding", reason, got)
	}
}

func TestAnydocDoesNotFallBackForAResourceLimit(t *testing.T) {
	const marker = "max_xml_nodes"
	err := fmt.Errorf("%w: %s", anydoc.ErrResourceLimit, marker)
	p := fallbackParser(nil, err, 1, nil)
	reason, got := needsConversionOf(t, p, "docx", []byte("bytes"))
	if reason != "" {
		t.Fatalf("fallback reason = %q, want no fallback for a resource limit", reason)
	}
	if !strings.Contains(got.Error(), marker) {
		t.Errorf("Parse error = %v, want the resource-limit detail kept", got)
	}
}

func TestAnydocDoesNotFallBackForAnEncryptedDocument(t *testing.T) {
	p := fallbackParser(nil, errors.New("anydoc: encrypted: document is encrypted"), 1, nil)
	reason, got := needsConversionOf(t, p, "pdf", []byte("bytes"))
	if reason != "" {
		t.Fatalf("fallback reason = %q, want no fallback for an encrypted PDF", reason)
	}
	if !strings.Contains(strings.ToLower(got.Error()), "encrypted") {
		t.Errorf("Parse error = %v, want the encryption cause kept", got)
	}
}

func TestAnydocDoesNotFallBackForLegacyAndOpenDocumentTypes(t *testing.T) {
	for _, fileType := range []string{"doc", "ppt", "odt", "odp", "ods", "rtf", "epub", "csv"} {
		t.Run(fileType, func(t *testing.T) {
			p := fallbackParser(nil, errors.New("anydoc: malformed: not a zip"), 1, nil)
			if reason, got := needsConversionOf(t, p, fileType, []byte("bytes")); reason != "" {
				t.Fatalf("fallback reason = %q (%v), want today's failure for %s", reason, got, fileType)
			}
		})
	}
}

func TestAnydocScannedPDFThresholdIsCharactersPerPage(t *testing.T) {
	cases := []struct {
		name    string
		chars   int
		pages   int
		pageErr error
		scanned bool
	}{
		{name: "below one page", chars: 49, pages: 1, scanned: true},
		{name: "at one page", chars: 50, pages: 1, scanned: false},
		{name: "above one page", chars: 51, pages: 1, scanned: false},
		{name: "just below two pages", chars: 99, pages: 2, scanned: true},
		{name: "exactly two pages", chars: 100, pages: 2, scanned: false},
		{name: "page count fails, below one page", chars: 49, pageErr: errors.New("broken xref"), scanned: true},
		{name: "page count fails, at one page", chars: 50, pageErr: errors.New("broken xref"), scanned: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			markdown := strings.Repeat("a", tc.chars)
			p := fallbackParser(&anydoc.Result{Markdown: markdown}, nil, tc.pages, tc.pageErr)
			reason, err := needsConversionOf(t, p, "pdf", []byte("%PDF"))
			if tc.scanned {
				if reason != types.ConversionReasonScanned {
					t.Fatalf("fallback reason = %q (%v), want %q for %d chars over %d pages",
						reason, err, types.ConversionReasonScanned, tc.chars, tc.pages)
				}
				return
			}
			if reason != "" {
				t.Fatalf("fallback reason = %q (%v), want no fallback for %d chars over %d pages",
					reason, err, tc.chars, tc.pages)
			}
		})
	}
}

func TestAnydocCountsOnlyNonWhitespaceRunesForTheScanThreshold(t *testing.T) {
	// 50 non-whitespace runes spread over whitespace still clear the
	// threshold, while a page of spaces alone is a scan.
	text := strings.Repeat(" ", 500) + strings.Repeat("a", 50) + strings.Repeat("\n\t", 200)
	p := fallbackParser(&anydoc.Result{Markdown: text}, nil, 1, nil)
	if reason, err := needsConversionOf(t, p, "pdf", []byte("%PDF")); reason != "" {
		t.Fatalf("fallback reason = %q (%v), want 50 non-whitespace runes to pass", reason, err)
	}

	blank := fallbackParser(&anydoc.Result{Markdown: strings.Repeat(" \n\t", 100)}, nil, 1, nil)
	if reason, err := needsConversionOf(t, blank, "pdf", []byte("%PDF")); reason != types.ConversionReasonScanned {
		t.Fatalf("fallback reason = %q (%v), want a whitespace-only page to be scanned", reason, err)
	}
}

func TestAnydocScannedOfficeDocumentIsBlankMarkdown(t *testing.T) {
	for _, fileType := range []string{"docx", "pptx", "xlsx"} {
		t.Run(fileType, func(t *testing.T) {
			blank := fallbackParser(&anydoc.Result{Markdown: " \n\t\n"}, nil, 0, nil)
			if reason, err := needsConversionOf(t, blank, fileType, []byte("zip")); reason != types.ConversionReasonScanned {
				t.Fatalf("fallback reason = %q (%v), want %q for blank Markdown", reason, err, types.ConversionReasonScanned)
			}

			readable := fallbackParser(&anydoc.Result{Markdown: "# Title\n\nText.\n"}, nil, 0, nil)
			if reason, err := needsConversionOf(t, readable, fileType, []byte("zip")); reason != "" {
				t.Fatalf("fallback reason = %q (%v), want no fallback for readable Markdown", reason, err)
			}
		})
	}
}

func TestAnydocDoesNotTreatABlankLegacyDocumentAsScanned(t *testing.T) {
	p := fallbackParser(&anydoc.Result{Markdown: ""}, nil, 0, nil)
	if reason, err := needsConversionOf(t, p, "doc", []byte("bytes")); reason != "" {
		t.Fatalf("fallback reason = %q (%v), want today's behaviour for a legacy type", reason, err)
	}
}

func TestAnydocRecordsTheParserOnItsResult(t *testing.T) {
	p := fallbackParser(&anydoc.Result{Markdown: strings.Repeat("text ", 20)}, nil, 1, nil)
	result, err := p.Parse(context.Background(), &types.ParseRequest{
		FileContent: []byte("%PDF"), FileName: "source.pdf", FileType: "pdf",
	})
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if result.Parser != types.DocumentParserAnydoc {
		t.Errorf("ParseResult.Parser = %q, want %q", result.Parser, types.DocumentParserAnydoc)
	}
}

func TestFormatRouterCarriesTheScanThreshold(t *testing.T) {
	// The router exposes no threshold of its own; the parser it builds uses
	// the configured one. A threshold of 0 means an empty anydoc PDF is not a
	// scan, because 0 characters per page is not below 0.
	p := NewFormatRouter(false, 0)
	if p.anydoc.minCharsPerPage != 0 {
		t.Errorf("router's AnydocParser.minCharsPerPage = %d, want 0", p.anydoc.minCharsPerPage)
	}
}

func TestPDFPageCountUsesTheRealPDF(t *testing.T) {
	content, err := os.ReadFile(filepath.Join("docling", "testdata", "scanned.pdf"))
	if err != nil {
		t.Fatalf("read the scanned fixture: %v", err)
	}
	pages, err := pdfPageCount(context.Background(), content)
	if err != nil {
		t.Fatalf("pdfPageCount: %v", err)
	}
	if pages != 1 {
		t.Errorf("pdfPageCount = %d, want the fixture's one page", pages)
	}
	if _, err := pdfPageCount(context.Background(), []byte("not a PDF")); err == nil {
		t.Error("pdfPageCount(non-PDF) = nil error, want the count to fail")
	}
}
