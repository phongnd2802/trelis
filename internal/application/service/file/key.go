// Package file holds the FileService that Source Files are stored with: one
// S3-compatible provider (ADR-0006).
package file

import (
	"fmt"
	"strings"

	"github.com/google/uuid"
)

// DocumentsPrefix is the prefix every Document's objects live under.
const DocumentsPrefix = "documents/"

// SourceKey is the object key of the Source File of one upload of a
// Document. Keys are built from IDs only, never from the uploaded name.
func SourceKey(documentID, uploadID uuid.UUID) string {
	return UploadPrefix(documentID, uploadID) + "source"
}

// FigureKey is the object key of one Figure of an upload. seq is the
// Figure's 1-based position in document order among the kept Figures, so a
// retried ingest builds the same key and overwrites the earlier attempt's
// object.
func FigureKey(documentID, uploadID uuid.UUID, seq int, ext string) string {
	return fmt.Sprintf("%sfigures/%d.%s", UploadPrefix(documentID, uploadID), seq, ext)
}

// MarkdownContentType is the media type the parsed Markdown is stored and
// served with.
const MarkdownContentType = "text/markdown; charset=utf-8"

// MarkdownKey is the object key of the parsed Markdown of one upload of a
// Document: the exact text the Chunks' offsets index into. It shares the
// upload's lifecycle and is removed with its prefix.
func MarkdownKey(documentID, uploadID uuid.UUID) string {
	return UploadPrefix(documentID, uploadID) + "parsed.md"
}

// ConvertedMarkdownKey is the object key of the Markdown a fallback converter
// produced for one upload, before it becomes the parsed Markdown. It lives
// next to parsed.md so every cleanup path that removes the upload removes it,
// and a retried conversion overwrites it.
func ConvertedMarkdownKey(documentID, uploadID uuid.UUID) string {
	return UploadPrefix(documentID, uploadID) + "converted.md"
}

// LayoutContentType is the media type the layout map is stored with.
const LayoutContentType = "application/json"

// LayoutKey is the object key of the layout map of one upload: the JSON
// entries aligning the converted Markdown's rune ranges to Source File pages.
// It shares the upload's lifecycle and is removed with its prefix.
func LayoutKey(documentID, uploadID uuid.UUID) string {
	return UploadPrefix(documentID, uploadID) + "layout.json"
}

// DocumentPrefix is the object key prefix of every upload of a Document.
func DocumentPrefix(documentID uuid.UUID) string {
	return fmt.Sprintf("%s%s/", DocumentsPrefix, documentID)
}

// UploadPrefix is the object key prefix of one upload of a Document.
func UploadPrefix(documentID, uploadID uuid.UUID) string {
	return fmt.Sprintf("%s%s/", DocumentPrefix(documentID), uploadID)
}

// ParseKey reads the Document and upload IDs out of an object key under
// DocumentsPrefix. It fails for a key that does not follow the
// documents/{document_id}/{upload_id}/... layout.
func ParseKey(key string) (documentID, uploadID uuid.UUID, err error) {
	rest, ok := strings.CutPrefix(key, DocumentsPrefix)
	if !ok {
		return uuid.Nil, uuid.Nil, fmt.Errorf("key %q is not under %s", key, DocumentsPrefix)
	}
	parts := strings.Split(rest, "/")
	if len(parts) < 3 {
		return uuid.Nil, uuid.Nil, fmt.Errorf("key %q does not follow the documents/{document_id}/{upload_id} layout", key)
	}
	documentID, err = uuid.Parse(parts[0])
	if err != nil {
		return uuid.Nil, uuid.Nil, fmt.Errorf("key %q document ID: %w", key, err)
	}
	uploadID, err = uuid.Parse(parts[1])
	if err != nil {
		return uuid.Nil, uuid.Nil, fmt.Errorf("key %q upload ID: %w", key, err)
	}
	return documentID, uploadID, nil
}
