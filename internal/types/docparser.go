package types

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
