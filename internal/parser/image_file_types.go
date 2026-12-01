package parser

// imageFileTypes are read by OCR through the fallback converter, never by
// anydoc. POST /documents accepts them only while a converter is configured,
// because an image has no text anydoc can index without OCR.
var imageFileTypes = map[string]struct{}{
	"png": {}, "jpg": {}, "jpeg": {}, "tif": {}, "tiff": {},
}

// IsImageFileType reports whether ext names an image Source File that only
// OCR reads.
func IsImageFileType(ext string) bool {
	return isImageFileType(NormalizeFileType(ext))
}

// isImageFileType is IsImageFileType for an already-normalized ext.
func isImageFileType(ext string) bool {
	_, ok := imageFileTypes[ext]
	return ok
}
