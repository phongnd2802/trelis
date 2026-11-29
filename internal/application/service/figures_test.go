package service

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/gif"
	"image/jpeg"
	"image/png"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/phongnd2802/trelis/internal/parser/anydoc"
	"github.com/phongnd2802/trelis/internal/types"
)

// pngBytes encodes a blank PNG of w by h pixels.
func pngBytes(t *testing.T, w, h int) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, w, h))); err != nil {
		t.Fatalf("encode png: %v", err)
	}
	return buf.Bytes()
}

// gifBytes encodes a blank GIF of w by h pixels.
func gifBytes(t *testing.T, w, h int) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := gif.Encode(&buf, image.NewRGBA(image.Rect(0, 0, w, h)), nil); err != nil {
		t.Fatalf("encode gif: %v", err)
	}
	return buf.Bytes()
}

// jpegBytes encodes a blank JPEG of w by h pixels.
func jpegBytes(t *testing.T, w, h int) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, image.NewRGBA(image.Rect(0, 0, w, h)), nil); err != nil {
		t.Fatalf("encode jpeg: %v", err)
	}
	return buf.Bytes()
}

// smallWebP is a valid 1x1 lossy WebP, decoded to prove the webp dimensions
// are read.
var smallWebP = mustBase64("UklGRiQAAABXRUJQVlA4IBgAAAAwAQCdASoBAAEAAwA0JaQAA3AA/vuUAAA=")

func mustBase64(s string) []byte {
	data, err := base64.StdEncoding.DecodeString(s)
	if err != nil {
		panic(err)
	}
	return data
}

// figureRef builds one image ref as the parser returns it.
func figureRef(name, mimeType string, data []byte) types.ImageRef {
	return types.ImageRef{
		Filename:    name,
		OriginalRef: anydoc.ImageDir + name,
		MimeType:    mimeType,
		ImageData:   data,
		Alt:         "chart",
		Section:     "Results",
	}
}

// figureSelectionFor builds the settings the ingest service passes, with
// many kept Figures and no thresholds unless a test sets them.
func figureSelectionFor(documentID, uploadID uuid.UUID) figureSelection {
	return figureSelection{
		DocumentID:     documentID,
		UploadID:       uploadID,
		FigureSettings: FigureSettings{MaxPerDocument: 100},
	}
}

func TestSelectFiguresKeepsAnImageAtTheByteThresholdAndSkipsOneUnder(t *testing.T) {
	data := pngBytes(t, 64, 64)
	ref := figureRef("image-1.png", "image/png", data)
	markdown := "Before ![chart](images/image-1.png) after."

	sel := figureSelectionFor(uuid.New(), uuid.New())
	sel.MinBytes = int64(len(data))
	kept, rewritten := selectFigures(markdown, []types.ImageRef{ref}, sel)
	if len(kept) != 1 || kept[0].Figure.SizeBytes != int64(len(data)) {
		t.Fatalf("kept %d Figures at the threshold, want the %d-byte image", len(kept), len(data))
	}
	if rewritten != "Before ![chart](figure:"+kept[0].Figure.ID.String()+") after." {
		t.Errorf("rewritten = %q, want the kept link pointing at the Figure", rewritten)
	}

	sel.MinBytes = int64(len(data)) + 1
	kept, rewritten = selectFigures(markdown, []types.ImageRef{ref}, sel)
	if len(kept) != 0 {
		t.Fatalf("kept %d Figures under the byte threshold, want none", len(kept))
	}
	if rewritten != "Before ![chart]() after." {
		t.Errorf("rewritten = %q, want the skipped link to keep its alt text", rewritten)
	}
}

func TestSelectFiguresKeepsAnImageAtThePixelThresholdAndSkipsOneUnder(t *testing.T) {
	for _, tc := range []struct {
		name string
		w, h int
		keep bool
	}{
		{name: "both sides at the threshold", w: 64, h: 64, keep: true},
		{name: "one side under", w: 63, h: 80},
		{name: "the other side under", w: 80, h: 63},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sel := figureSelectionFor(uuid.New(), uuid.New())
			sel.MinSidePx = 64
			ref := figureRef("image-1.png", "image/png", pngBytes(t, tc.w, tc.h))

			kept, rewritten := selectFigures("![chart](images/image-1.png)", []types.ImageRef{ref}, sel)
			if tc.keep && (len(kept) != 1 || kept[0].Figure.Width == nil || *kept[0].Figure.Width != tc.w) {
				t.Fatalf("kept %d Figures for %dx%d, want the image with its dimensions", len(kept), tc.w, tc.h)
			}
			if !tc.keep {
				if len(kept) != 0 {
					t.Fatalf("kept %d Figures under the pixel threshold, want none", len(kept))
				}
				if rewritten != "![chart]()" {
					t.Errorf("rewritten = %q, want the skipped link", rewritten)
				}
			}
		})
	}
}

func TestSelectFiguresMeasuresEveryRasterType(t *testing.T) {
	for _, tc := range []struct {
		name string
		ref  types.ImageRef
	}{
		{name: "png", ref: figureRef("image-1.png", "image/png", pngBytes(t, 2, 3))},
		{name: "gif", ref: figureRef("image-1.gif", "image/gif", gifBytes(t, 2, 3))},
		{name: "jpeg", ref: figureRef("image-1.jpg", "image/jpeg", jpegBytes(t, 2, 3))},
		{name: "webp", ref: figureRef("image-1.webp", "image/webp", smallWebP)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			kept, _ := selectFigures("![chart](images/image-1."+strings.TrimPrefix(tc.ref.Filename, "image-1.")+")",
				[]types.ImageRef{tc.ref}, figureSelectionFor(uuid.New(), uuid.New()))
			if len(kept) != 1 {
				t.Fatalf("kept %d Figures, want the image", len(kept))
			}
			wantWidth, wantHeight := 2, 3
			if tc.name == "webp" {
				wantWidth, wantHeight = 1, 1
			}
			figure := kept[0].Figure
			if figure.Width == nil || *figure.Width != wantWidth ||
				figure.Height == nil || *figure.Height != wantHeight {
				t.Errorf("%s dimensions = %vx%v, want %dx%d", tc.name, figure.Width, figure.Height, wantWidth, wantHeight)
			}
			if figure.MediaType != "image/"+tc.name {
				t.Errorf("%s media type = %q, want image/%s", tc.name, figure.MediaType, tc.name)
			}
		})
	}
}

func TestSelectFiguresChecksAnUndecodableTypeByBytesOnly(t *testing.T) {
	data := []byte("an EMF blob no decoder in this build reads")
	ref := figureRef("image-1.emf", "image/x-emf", data)
	sel := figureSelectionFor(uuid.New(), uuid.New())
	sel.MinSidePx = 10000
	sel.MinBytes = int64(len(data))

	kept, _ := selectFigures("![chart](images/image-1.emf)", []types.ImageRef{ref}, sel)
	if len(kept) != 1 {
		t.Fatalf("kept %d undecodable images at the byte threshold, want the image", len(kept))
	}
	if kept[0].Figure.Width != nil || kept[0].Figure.Height != nil {
		t.Errorf("dimensions = %vx%v, want unknown for a type no decoder reads",
			kept[0].Figure.Width, kept[0].Figure.Height)
	}
}

func TestSelectFiguresDedupesIdenticalBytesToTheFirstFigure(t *testing.T) {
	data := pngBytes(t, 70, 70)
	sel := figureSelectionFor(uuid.New(), uuid.New())
	refs := []types.ImageRef{
		figureRef("image-1.png", "image/png", data),
		figureRef("image-2.png", "image/png", data),
	}
	markdown := "![first](images/image-1.png) and ![second](images/image-2.png)"

	kept, rewritten := selectFigures(markdown, refs, sel)
	if len(kept) != 1 {
		t.Fatalf("kept %d Figures for identical bytes, want one stored Figure", len(kept))
	}
	id := kept[0].Figure.ID
	if want := "![first](figure:" + id.String() + ") and ![second](figure:" + id.String() + ")"; rewritten != want {
		t.Errorf("rewritten = %q, want both links pointing at the one Figure", rewritten)
	}
}

func TestSelectFiguresStopsAtTheDocumentCap(t *testing.T) {
	refs := []types.ImageRef{
		figureRef("image-1.png", "image/png", pngBytes(t, 10, 10)),
		figureRef("image-2.png", "image/png", pngBytes(t, 11, 10)),
		figureRef("image-3.png", "image/png", pngBytes(t, 12, 10)),
	}
	sel := figureSelectionFor(uuid.New(), uuid.New())
	sel.MaxPerDocument = 2
	markdown := "![a](images/image-1.png) ![b](images/image-2.png) ![c](images/image-3.png)"

	kept, rewritten := selectFigures(markdown, refs, sel)
	if len(kept) != 2 {
		t.Fatalf("kept %d Figures past a cap of 2, want 2", len(kept))
	}
	if kept[0].Figure.Seq != 1 || kept[1].Figure.Seq != 2 {
		t.Errorf("seqs = %d,%d, want 1,2", kept[0].Figure.Seq, kept[1].Figure.Seq)
	}
	if !strings.HasSuffix(rewritten, "![c]()") {
		t.Errorf("rewritten = %q, want the image past the cap left with its alt text only", rewritten)
	}
}

func TestSelectFiguresLeavesAnImageWithNoBytesSkipped(t *testing.T) {
	// The Markdown references an image the parser returned no bytes for, as
	// happens when the document model dropped it.
	kept, rewritten := selectFigures("![chart](images/image-1.png)", nil, figureSelectionFor(uuid.New(), uuid.New()))
	if len(kept) != 0 {
		t.Fatalf("kept %d Figures for a reference with no bytes, want none", len(kept))
	}
	if rewritten != "![chart]()" {
		t.Errorf("rewritten = %q, want the reference skipped with its alt kept", rewritten)
	}
}

func TestSelectFiguresKeepsAnImageTheMarkdownDoesNotCite(t *testing.T) {
	// Documents can carry an image outside the body the Markdown renders,
	// such as a header image. The parser still returns its bytes, so it is a
	// Figure of the Document even though no Chunk links to it.
	ref := figureRef("image-1.png", "image/png", pngBytes(t, 70, 70))

	kept, rewritten := selectFigures("", []types.ImageRef{ref}, figureSelectionFor(uuid.New(), uuid.New()))
	if len(kept) != 1 || kept[0].Figure.Seq != 1 {
		t.Fatalf("kept %d Figures, want the uncited image as seq 1", len(kept))
	}
	if rewritten != "" {
		t.Errorf("rewritten = %q, want the blank Markdown unchanged", rewritten)
	}
}

func TestSelectFiguresIsDeterministic(t *testing.T) {
	documentID, uploadID := uuid.New(), uuid.New()
	markdown := "![one](images/image-1.png) ![two](images/image-2.png)"
	refs := []types.ImageRef{
		figureRef("image-1.png", "image/png", pngBytes(t, 20, 20)),
		figureRef("image-2.png", "image/png", gifBytes(t, 30, 30)),
	}
	sel := figureSelectionFor(documentID, uploadID)

	first, _ := selectFigures(markdown, refs, sel)
	second, _ := selectFigures(markdown, refs, sel)
	if len(first) != 2 || len(second) != 2 {
		t.Fatalf("kept %d then %d Figures, want both runs to keep 2", len(first), len(second))
	}
	for i := range first {
		if first[i].Figure.ID != second[i].Figure.ID || first[i].Figure.Seq != second[i].Figure.Seq ||
			first[i].Figure.ObjectKey != second[i].Figure.ObjectKey {
			t.Errorf("run 2 Figure %d = %+v, want the deterministic %+v", i, second[i].Figure, first[i].Figure)
		}
	}
	if first[0].Figure.ID == first[1].Figure.ID {
		t.Error("two kept Figures share one ID, want one per seq")
	}
	if !slices.Equal([]string{first[0].Figure.ObjectKey, first[1].Figure.ObjectKey}, []string{
		"documents/" + documentID.String() + "/" + uploadID.String() + "/figures/1.png",
		"documents/" + documentID.String() + "/" + uploadID.String() + "/figures/2.gif",
	}) {
		t.Errorf("object keys = %q, %q; want figures/{seq}.{ext} under the upload",
			first[0].Figure.ObjectKey, first[1].Figure.ObjectKey)
	}

	// A new upload is a new set of Figures.
	other, _ := selectFigures(markdown, refs, figureSelectionFor(documentID, uuid.New()))
	if other[0].Figure.ID == first[0].Figure.ID {
		t.Error("a new upload kept the previous upload's Figure ID, want a new set")
	}
}

func TestSelectFiguresDoesNotTrustADeclaredRasterType(t *testing.T) {
	svg := []byte(`<?xml version="1.0" encoding="UTF-8"?><svg xmlns="http://www.w3.org/2000/svg"></svg>`)
	ref := figureRef("image-1.png", "image/png", svg)

	kept, _ := selectFigures("![chart](images/image-1.png)", []types.ImageRef{ref}, figureSelectionFor(uuid.New(), uuid.New()))
	if len(kept) != 1 {
		t.Fatalf("kept %d Figures, want the SVG kept", len(kept))
	}
	for _, raster := range []string{"image/png", "image/jpeg", "image/gif", "image/webp"} {
		if kept[0].Figure.MediaType == raster {
			t.Errorf("media type = %q for SVG bytes declared image/png, want a type the bytes back", kept[0].Figure.MediaType)
		}
	}
}

func TestSelectFiguresFallsBackToTheDeclaredTypeAndOctetStream(t *testing.T) {
	data := []byte("bytes no decoder reads")
	for _, tc := range []struct {
		declared string
		want     string
	}{
		{declared: "image/svg+xml", want: "image/svg+xml"},
		{declared: "", want: "application/octet-stream"},
	} {
		ref := figureRef("image-1.svg", tc.declared, data)
		kept, _ := selectFigures("![chart](images/image-1.svg)", []types.ImageRef{ref}, figureSelectionFor(uuid.New(), uuid.New()))
		if len(kept) != 1 || kept[0].Figure.MediaType != tc.want {
			t.Errorf("declared %q stored media type = %q, want %q", tc.declared, kept[0].Figure.MediaType, tc.want)
		}
	}
}
