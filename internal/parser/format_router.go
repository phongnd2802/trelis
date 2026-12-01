package parser

import (
	"context"
	"errors"
	"maps"
	"slices"

	"github.com/phongnd2802/trelis/internal/parser/anydoc"
	"github.com/phongnd2802/trelis/internal/types"
)

// ErrUnsupportedFileType means no parser reads the Source File's type. Upload
// accepts only SupportedFileTypes, so ingest meeting it is a bug.
var ErrUnsupportedFileType = errors.New("unsupported file type")

// SupportedFileTypes returns, sorted, every file type upload accepts: plain
// text plus what anydoc converts, and the image types OCR reads through a
// Converter when converter is true. POST /documents accepts exactly these, so
// an upload is never accepted that ingest cannot read.
func SupportedFileTypes(converter bool) []string {
	all := slices.Collect(maps.Keys(plainTextFileTypes))
	all = append(all, anydoc.SupportedFileTypes()...)
	if converter {
		all = append(all, slices.Collect(maps.Keys(imageFileTypes))...)
	}
	slices.Sort(all)
	return all
}

// SupportsFileType reports whether ingest can parse a Source File of type ext
// (whether or not the anydoc binding is linked into this build). Image types
// count only when converter is true, because they need the Docling Converter.
func SupportsFileType(ext string, converter bool) bool {
	ext = NormalizeFileType(ext)
	return isPlainTextFileType(ext) || anydoc.Supports(ext, "") || (converter && isImageFileType(ext))
}

// FormatRouter sends plain text to PlainTextParser, an image straight to the
// fallback converter and every other supported type to AnydocParser.
type FormatRouter struct {
	plainText *PlainTextParser
	anydoc    *AnydocParser
}

// NewFormatRouter returns the parser the ingest service uses.
// minCharsPerPage is the scan threshold passed to the anydoc parser: a PDF
// with fewer non-whitespace runes per page is reported as a scan.
func NewFormatRouter(extractImages bool, minCharsPerPage int) *FormatRouter {
	return &FormatRouter{
		plainText: NewPlainTextParser(),
		anydoc:    NewAnydocParser(extractImages, minCharsPerPage),
	}
}

// Parse turns req's Source File into Markdown through the parser for its type.
// An image has no text anydoc could read, so it is reported as needing OCR
// directly, with no anydoc attempt.
func (p *FormatRouter) Parse(ctx context.Context, req *types.ParseRequest) (*types.ParseResult, error) {
	fileType := fileTypeOf(req)
	if isImageFileType(fileType) {
		return nil, &types.NeedsConversionError{Reason: types.ConversionReasonImage}
	}
	if isPlainTextFileType(fileType) {
		return p.plainText.Parse(ctx, req)
	}
	return p.anydoc.Parse(ctx, req)
}
