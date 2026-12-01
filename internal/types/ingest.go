package types

// ConvertedSource names a stored conversion of one upload: the Converter
// that made it and the object key of the Markdown to index. It stays generic
// so a second converter, such as a VLM step, adds no new shape.
type ConvertedSource struct {
	// Converter is the Document's recorded parser name for the conversion,
	// such as DocumentParserDocling.
	Converter DocumentParser
	// Key is the object key of the converted Markdown.
	Key string
}

// ParseOutcome reports what ParseAndChunk did, in the small shape the
// workflow keeps in its history. The full chunking report, which names tiers
// and rejected reasons, stays inside the activity and its log.
type ParseOutcome struct {
	// Chunks is how many embedded Chunks were stored.
	Chunks int
	// NeedsConversion is ConversionReasonAnydocError,
	// ConversionReasonScanned or ConversionReasonImage when the Source File
	// needs the fallback converter, else empty.
	NeedsConversion ConversionReason
}

// ConversionRequest is one Source File handed to a fallback converter. The
// file name is for the converter's own format detection only; it is never
// logged.
type ConversionRequest struct {
	FileName string
	Content  []byte
	// ForceOCR asks the converter to OCR every page instead of using a text
	// layer it finds.
	ForceOCR bool
}

// ConversionResult is what a fallback converter produced: the Markdown to
// index and the JSON layout entries aligning its rune ranges to the Source
// File's pages.
type ConversionResult struct {
	Markdown string
	Layout   []byte
}

// LayoutEntry is one aligned element of a converted Source File: the rune
// range of the Markdown it covers and the page it came from. The layout
// object also carries a bounding box, which ingest does not read.
type LayoutEntry struct {
	// Start is the first rune of the Markdown the element covers.
	Start int `json:"start"`
	// End is the rune just past the element's last one.
	End int `json:"end"`
	// Page is the element's 1-based Source File page.
	Page int `json:"page"`
}

// UnparseableError explains why a Document's Source File cannot be turned
// into text. Reason is short and carries no Document content or file name,
// because it is stored in the Document's parse_error and shown to its
// readers.
type UnparseableError struct {
	// Reason is what the Document's parse_error records.
	Reason string
	cause  error
}

// NewUnparseableError returns an UnparseableError with a reason safe to show
// and store, wrapping cause for server-side context.
func NewUnparseableError(reason string, cause error) *UnparseableError {
	return &UnparseableError{Reason: reason, cause: cause}
}

// Error returns the reason and, when there is one, the underlying cause.
func (e *UnparseableError) Error() string {
	if e.cause == nil {
		return e.Reason
	}
	return e.Reason + ": " + e.cause.Error()
}

// Unwrap returns the error that caused the parse to fail.
func (e *UnparseableError) Unwrap() error { return e.cause }

// DocumentNotFoundError means the Document an ingest workflow was started for
// no longer exists. Retrying cannot help, and there is no row left to mark
// failed.
type DocumentNotFoundError struct{}

// Error returns the reason the workflow records in its history.
func (e *DocumentNotFoundError) Error() string { return "the Document does not exist" }

// EmbeddingUnconfiguredError means models.embedding names no provider, so a
// Document cannot be embedded. Retrying cannot help until an operator sets
// one, and the message is safe to store in the Document's parse_error.
type EmbeddingUnconfiguredError struct{}

// Error returns the reason shown beside a Document that failed ingest and
// recorded in the workflow history.
func (e *EmbeddingUnconfiguredError) Error() string { return "no embedding model is configured" }

// SupersededUploadError means the upload an ingest activity was working for
// has been replaced by a newer one. Retrying cannot help: the newer upload's
// workflow owns the Document now, and the stale activity must not write
// anything or mark the new upload failed.
type SupersededUploadError struct{}

// Error returns the reason the workflow records in its history.
func (e *SupersededUploadError) Error() string { return "the upload was superseded by a newer one" }
