package types

// DocumentParser names whatever produced a Document's Markdown, recorded on
// the Document (ADR-0019). It is the recorded parser name, so a Converter
// such as Docling contributes its own there; the conversion step itself stays
// a Converter.
type DocumentParser string

const (
	// DocumentParserPlaintext is the reader for txt, md and markdown files.
	DocumentParserPlaintext DocumentParser = "plaintext"
	// DocumentParserAnydoc is the in-process anydoc engine.
	DocumentParserAnydoc DocumentParser = "anydoc"
	// DocumentParserDocling is the name recorded for the docling-serve OCR
	// fallback Converter.
	DocumentParserDocling DocumentParser = "docling"
)

// ConversionReason names why a Source File needs the fallback converter. It
// carries no content and must be safe to store and log.
type ConversionReason string

const (
	// ConversionReasonAnydocError means anydoc could not read the file.
	ConversionReasonAnydocError ConversionReason = "anydoc_error"
	// ConversionReasonScanned means the file has too little text to index,
	// such as a PDF with no text layer.
	ConversionReasonScanned ConversionReason = "scanned"
	// ConversionReasonImage means the file is an image, which only OCR reads.
	ConversionReasonImage ConversionReason = "image"
)

// NeedsConversionError means a Source File the parser supports cannot be
// indexed from its own text and needs the fallback converter. It is not a
// failure: ingest converts the file and parses the result again.
type NeedsConversionError struct {
	// Reason is ConversionReasonAnydocError, ConversionReasonScanned or
	// ConversionReasonImage.
	Reason ConversionReason
}

func (e *NeedsConversionError) Error() string {
	return "the Source File needs conversion: " + string(e.Reason)
}

type ParseRequest struct {
	FileContent []byte
	FileName    string
	FileType    string
	Title       string
}

type ParseResult struct {
	MarkdownContent string
	ImageRefs       []ImageRef
	ImageDirPath    string
	Metadata        map[string]string
	Error           string
	SourceBlocks    []SourceBlock
	// Parser is the parser that produced MarkdownContent, recorded on the
	// Document in the transaction that commits the Chunks.
	Parser DocumentParser
}

type ImageRef struct {
	Filename    string
	OriginalRef string
	MimeType    string
	StorageKey  string
	ImageData   []byte
	IsOriginal  bool
	// Alt is the image's alternative text as the document author wrote it,
	// empty when the document carries none.
	Alt string
	// Section is the text of the nearest heading above the image, empty when
	// the image sits before the first heading.
	Section string
}
