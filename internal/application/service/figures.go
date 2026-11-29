package service

import (
	"bytes"
	"crypto/sha256"
	"image"
	_ "image/gif"  // registers the GIF decoder for image.DecodeConfig
	_ "image/jpeg" // registers the JPEG decoder for image.DecodeConfig
	_ "image/png"  // registers the PNG decoder for image.DecodeConfig
	"net/http"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/google/uuid"
	_ "golang.org/x/image/webp" // registers the WebP decoder for image.DecodeConfig

	"github.com/phongnd2802/trelis/internal/application/service/file"
	"github.com/phongnd2802/trelis/internal/parser/anydoc"
	"github.com/phongnd2802/trelis/internal/types"
)

// FigureSettings is the configured Figure behaviour ingest runs: whether
// images become Figures at all, which ones are too small to keep, and how
// many one Document may keep. Its zero value selects nothing.
type FigureSettings struct {
	Enabled        bool
	MinSidePx      int
	MinBytes       int64
	MaxPerDocument int
}

// figureSelection is the settings one parse selects Figures with.
type figureSelection struct {
	DocumentID uuid.UUID
	UploadID   uuid.UUID
	FigureSettings
}

// selectedFigure is one Figure chosen for storage with the bytes that become
// its object. The service writes the object before the transaction that
// commits the Figure row, and a retry overwrites the same key.
type selectedFigure struct {
	Figure *types.Figure
	Data   []byte
}

// figureLink matches one image link anydoc writes in place, such as
// ![chart](images/image-1.png). It matches anydoc's own ImageDir prefix, so a
// caller's ordinary Markdown link to an outside URL is never rewritten.
var figureLink = regexp.MustCompile(`!\[([^\]\n]*)\]\(` + regexp.QuoteMeta(anydoc.ImageDir) + `([^)\s]+)\)`)

// selectFigures chooses which of a parse's images become Figures and rewrites
// their Markdown links. It does no I/O.
//
// Every image the parser returned is considered, whether or not the Markdown
// cites it. One is kept when its bytes are at least MinBytes long and, when a
// decoder reads the type, both sides are at least MinSidePx pixels. Kept
// Figures are numbered from 1 in the parser's document order and get an ID
// derived from the upload and the seq, so a retried parse rebuilds the same
// set. Identical bytes become one Figure. At most MaxPerDocument Figures are
// kept; a later image is skipped.
//
// A link to a kept Figure becomes ![alt](figure:{id}); a link to a skipped
// image or to one the parser returned no bytes for becomes ![alt](), keeping
// the alt text in the Chunk.
func selectFigures(markdown string, refs []types.ImageRef, sel figureSelection) ([]selectedFigure, string) {
	keptByRef := make(map[string]*types.Figure, len(refs))
	byHash := make(map[[sha256.Size]byte]*types.Figure)
	kept := make([]selectedFigure, 0, len(refs))
	seq := 0
	for _, ref := range refs {
		hash := sha256.Sum256(ref.ImageData)
		if figure, ok := byHash[hash]; ok {
			keptByRef[ref.OriginalRef] = figure
			continue
		}

		width, height, measured := imageDimensions(ref.ImageData)
		if int64(len(ref.ImageData)) < sel.MinBytes ||
			(measured && (width < sel.MinSidePx || height < sel.MinSidePx)) ||
			seq >= sel.MaxPerDocument {
			continue
		}

		seq++
		mediaType, ext := storedMediaType(ref, ref.ImageData)
		figure := &types.Figure{
			ID:         uuid.NewSHA1(sel.UploadID, []byte(strconv.Itoa(seq))),
			DocumentID: sel.DocumentID,
			UploadID:   sel.UploadID,
			Seq:        seq,
			MediaType:  mediaType,
			ObjectKey:  file.FigureKey(sel.DocumentID, sel.UploadID, seq, ext),
			Alt:        ref.Alt,
			Section:    ref.Section,
			SizeBytes:  int64(len(ref.ImageData)),
		}
		if measured {
			figure.Width, figure.Height = &width, &height
		}
		byHash[hash] = figure
		keptByRef[ref.OriginalRef] = figure
		kept = append(kept, selectedFigure{Figure: figure, Data: ref.ImageData})
	}

	rewritten := figureLink.ReplaceAllStringFunc(markdown, func(link string) string {
		match := figureLink.FindStringSubmatch(link)
		alt, target := match[1], anydoc.ImageDir+match[2]
		if figure, ok := keptByRef[target]; ok {
			return figureLinkFor(alt, figure.ID)
		}
		return skippedFigureLink(alt)
	})
	return kept, rewritten
}

// imageDimensions reads width and height from the image bytes. ok is false
// when no registered decoder reads the type, such as EMF, WMF or SVG, in
// which case only the byte threshold can judge the image.
func imageDimensions(data []byte) (width, height int, ok bool) {
	config, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return 0, 0, false
	}
	return config.Width, config.Height, true
}

// storedMediaType decides what a Figure is served as and the object key's
// extension. The bytes win over the container's declared type: only bytes
// that sniff as one of the raster types are served inline. A declared raster
// type the bytes do not back is replaced by what they are, so an SVG named
// image/png is never served as a PNG. Any other image keeps its declared
// type, and a type-less one is application/octet-stream.
func storedMediaType(ref types.ImageRef, data []byte) (mediaType, ext string) {
	sniffed := http.DetectContentType(data)
	declared := strings.TrimSpace(ref.MimeType)
	switch {
	case types.IsRasterMediaType(sniffed), types.IsRasterMediaType(declared):
		// The sniff decides a raster claim, including one the declared type
		// makes and the bytes do not back.
		mediaType = sniffed
	case declared != "":
		mediaType = declared
	default:
		mediaType = "application/octet-stream"
	}
	return mediaType, figureExt(mediaType, ref.Filename)
}

// figureExt is the extension a Figure's object key carries: the canonical one
// for a raster media type, else the source file's, else bin.
func figureExt(mediaType, filename string) string {
	if ext, ok := types.FigureExtension(mediaType); ok {
		return ext
	}
	if ext := strings.TrimPrefix(strings.ToLower(filepath.Ext(filename)), "."); ext != "" {
		return ext
	}
	return "bin"
}

// figureLinkFor is the Markdown link a kept Figure leaves in the Chunk text.
func figureLinkFor(alt string, id uuid.UUID) string {
	return "![" + alt + "](figure:" + id.String() + ")"
}

// skippedFigureLink keeps a skipped image's alt text, so the Chunk still says
// what the image was.
func skippedFigureLink(alt string) string {
	return "![" + alt + "]()"
}
