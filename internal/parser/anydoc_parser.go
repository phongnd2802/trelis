package parser

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"unicode"

	"github.com/pdfcpu/pdfcpu/pkg/api"
	"github.com/pdfcpu/pdfcpu/pkg/pdfcpu/model"
	"go.uber.org/zap"

	"github.com/phongnd2802/trelis/internal/logger"
	"github.com/phongnd2802/trelis/internal/parser/anydoc"
	"github.com/phongnd2802/trelis/internal/types"
)

// doclingFallbackFormats are the file types both anydoc and Docling read. A
// failure or a scan in one of them asks ingest for the fallback converter;
// every other type keeps today's behaviour (ADR-0019).
var doclingFallbackFormats = map[string]bool{
	"pdf":  true,
	"docx": true,
	"pptx": true,
	"xlsx": true,
}

// AnydocParser converts a document with the in-process anydoc engine. It
// reports a *types.NeedsConversionError for the types Docling also reads when
// anydoc cannot read the file or the file is a scan, so ingest can convert it
// with docling-serve and index that text instead.
type AnydocParser struct {
	extractImages bool
	// minCharsPerPage is the non-whitespace character count per page below
	// which a PDF counts as a scan.
	minCharsPerPage int
	// convert is anydoc.Convert, a seam the fallback tests replace.
	convert func([]byte, anydoc.Options) (*anydoc.Result, error)
	// pageCount counts a PDF's pages; a failure counts one page.
	pageCount func(context.Context, []byte) (int, error)
}

func (r *AnydocParser) Parse(ctx context.Context, req *types.ParseRequest) (*types.ParseResult, error) {
	format, ok := anydoc.FormatForFile(req.FileType, req.FileName)
	if !ok {
		return nil, fmt.Errorf("anydoc engine: %w %q", ErrUnsupportedFileType, fileTypeOf(req))
	}

	converted, err := r.convert(req.FileContent, anydoc.Options{
		Format:     format,
		WithAssets: r.extractImages,
	})
	if err != nil {
		if !doclingFallbackFormats[format] || !conversionCanHelp(err) {
			return nil, fmt.Errorf("anydoc conversion failed for %q: %w", req.FileName, err)
		}
		// The cause can name the file, which no log or workflow history may
		// carry; the reason is the safe part.
		return nil, &types.NeedsConversionError{Reason: types.ConversionReasonAnydocError}
	}

	if doclingFallbackFormats[format] && r.looksScanned(ctx, format, converted, req.FileContent) {
		return nil, &types.NeedsConversionError{Reason: types.ConversionReasonScanned}
	}

	if converted.AssetsError != nil {
		// ParseRequest carries no Document ID, and a file name is never
		// logged; the error is the only safe detail here.
		logger.Ctx(ctx).Warn("anydoc parsed text but dropped images", zap.Error(converted.AssetsError))
	}
	return &types.ParseResult{
		MarkdownContent: converted.Markdown,
		ImageRefs:       imageRefsFromAssets(converted.Assets),
		Parser:          types.DocumentParserAnydoc,
		Metadata: map[string]string{
			"parser":         "anydoc-go",
			"anydoc_version": anydoc.Version(),
			"source_format":  format,
		},
	}, nil
}

// conversionCanHelp reports whether Docling may read a file anydoc rejected.
// A missing binding, a parser budget and an encrypted file cannot be fixed by
// another converter, so they fail as before.
func conversionCanHelp(err error) bool {
	return !errors.Is(err, anydoc.ErrUnavailable) &&
		!errors.Is(err, anydoc.ErrResourceLimit) &&
		!anydoc.Encrypted(err)
}

// looksScanned reports whether a readable file has too little text to index:
// a PDF below minCharsPerPage non-whitespace runes per page on average, or a
// docx, pptx or xlsx whose Markdown is blank.
func (r *AnydocParser) looksScanned(ctx context.Context, format string, converted *anydoc.Result, content []byte) bool {
	if converted == nil {
		return false
	}
	switch format {
	case "pdf":
		pages := 1
		if r.pageCount != nil {
			counted, err := r.pageCount(ctx, content)
			if err != nil || counted < 1 {
				// A count that fails is treated as one page, so a file with
				// no text still falls back instead of failing the count.
				logger.Ctx(ctx).Debug("anydoc: PDF page count failed; counting one page", zap.Error(err))
			} else {
				pages = counted
			}
		}
		return nonWhitespaceRunes(converted.Markdown) < r.minCharsPerPage*pages
	case "docx", "pptx", "xlsx":
		return strings.TrimSpace(converted.Markdown) == ""
	}
	return false
}

// nonWhitespaceRunes counts the runes of s that are not whitespace.
func nonWhitespaceRunes(s string) int {
	count := 0
	for _, r := range s {
		if !unicode.IsSpace(r) {
			count++
		}
	}
	return count
}

// pdfPageCount counts a PDF's pages with a relaxed validation config, so a
// slightly malformed scan is still counted. It reads from a fresh reader, so
// the caller's bytes are not consumed.
func pdfPageCount(ctx context.Context, content []byte) (int, error) {
	conf := model.NewDefaultConfiguration()
	conf.ValidationMode = model.ValidationRelaxed
	return api.PageCount(ctx, bytes.NewReader(content), conf)
}

func imageRefsFromAssets(assets []anydoc.Asset) []types.ImageRef {
	if len(assets) == 0 {
		return nil
	}

	refs := make([]types.ImageRef, 0, len(assets))
	for _, asset := range assets {
		ref := anydoc.ImageDir + asset.Name
		refs = append(refs, types.ImageRef{
			Filename:    asset.Name,
			OriginalRef: ref,
			MimeType:    asset.MediaType,
			ImageData:   asset.Data,
			Alt:         asset.Alt,
			Section:     asset.Section,
		})
	}

	return refs
}

func fileTypeOf(req *types.ParseRequest) string {
	if ft := NormalizeFileType(req.FileType); ft != "" {
		return ft
	}

	return NormalizeFileType(filepath.Ext(req.FileName))
}

// NewAnydocParser returns the anydoc parser. A PDF whose non-whitespace rune
// count divided by its page count is below minCharsPerPage is reported as a
// scan; zero sends no readable PDF to Docling.
func NewAnydocParser(extractImages bool, minCharsPerPage int) *AnydocParser {
	return &AnydocParser{
		extractImages:   extractImages,
		minCharsPerPage: minCharsPerPage,
		convert:         anydoc.Convert,
		pageCount:       pdfPageCount,
	}
}
