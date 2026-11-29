package types

import (
	"time"

	"github.com/google/uuid"
)

// Figure is one image taken out of a Document when it is parsed (ADR-0006,
// GLOSSARY.md). Its bytes live in object storage under ObjectKey; this is the
// row a reader finds through the API. The JSON form is not exposed yet: a
// Chunk cites a Figure by ID in its text, and the bytes are read from the
// Figure route.
type Figure struct {
	ID         uuid.UUID
	DocumentID uuid.UUID
	// UploadID is the upload the Figure was taken out of. Only a Figure of
	// the Document's current upload is ever served.
	UploadID uuid.UUID
	// Seq is the Figure's 1-based position in the Document's Markdown among
	// the kept Figures.
	Seq int
	// MediaType is what the Figure route sends back: the sniffed raster type
	// when the bytes are one, else the type the container declared.
	MediaType string
	// ObjectKey is the Figure's key in object storage.
	ObjectKey string
	// Alt is the image's alternative text, empty when the document has none.
	Alt string
	// Section is the text of the nearest heading above the image, empty when
	// it sits before the first heading.
	Section   string
	SizeBytes int64
	// Width and Height are nil when no decoder could read the dimensions,
	// such as for an EMF or SVG.
	Width     *int
	Height    *int
	CreatedAt time.Time
}

// rasterFigureExtensions maps each raster Figure media type to the extension
// its object key carries. Only these types are served inline.
var rasterFigureExtensions = map[string]string{
	"image/png":  "png",
	"image/jpeg": "jpg",
	"image/gif":  "gif",
	"image/webp": "webp",
}

// IsRasterMediaType reports whether a Figure of mediaType may be served
// inline. Only the four raster types qualify; everything else, SVG included,
// is an attachment.
func IsRasterMediaType(mediaType string) bool {
	_, ok := rasterFigureExtensions[mediaType]
	return ok
}

// FigureExtension returns the object key extension a raster media type
// carries; ok is false for a type that is not served inline.
func FigureExtension(mediaType string) (ext string, ok bool) {
	ext, ok = rasterFigureExtensions[mediaType]
	return ext, ok
}
