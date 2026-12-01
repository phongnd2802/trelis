//go:build integration

package integration

import (
	"bytes"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"slices"
	"strings"
	"testing"
)

// tinyPNG returns a small valid PNG, generated rather than committed.
func tinyPNG(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 2, 2))
	img.Set(0, 0, color.White)
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("encode PNG: %v", err)
	}
	return buf.Bytes()
}

// tinyJPEG returns a small valid JPEG, generated rather than committed.
func tinyJPEG(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 2, 2))
	img.Set(0, 0, color.White)
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, nil); err != nil {
		t.Fatalf("encode JPEG: %v", err)
	}
	return buf.Bytes()
}

// TestAnImageWithNoOcrTextFails covers an image whose OCR found nothing: the
// conversion succeeds with blank Markdown and the Document fails exactly as an
// empty Document does, storing no Chunks.
func TestAnImageWithNoOcrTextFails(t *testing.T) {
	docling, submissions := fakeDoclingServeMarkdown(t, "")
	tr := startWith(t,
		"TRELIS_PARSING_DOCLING_BASE_URL="+docling.URL,
		"TRELIS_PARSING_DOCLING_POLL_INTERVAL=10ms",
		"TRELIS_PARSING_DOCLING_TIMEOUT=30s",
	)
	alice := tr.principalKey(t, "alice")
	id := tr.uploadBytes(t, alice, "page.png", tinyPNG(t))
	doc := tr.waitForIngest(t, alice, id)
	if doc.ParseStatus != "failed" {
		t.Fatalf("parse_status = %q, want failed", doc.ParseStatus)
	}
	if doc.ParseError != "the Source File has no extractable text" {
		t.Errorf("parse_error = %q, want %q", doc.ParseError, "the Source File has no extractable text")
	}
	if chunks := tr.chunkContents(t, id); len(chunks) != 0 {
		t.Errorf("Chunks = %q, want none for an image OCR found no text in", chunks)
	}
	if submissions.Count() != 1 {
		t.Errorf("docling submissions = %d, want the image submitted once", submissions.Count())
	}
	if forced := submissions.ForcedOCR(); len(forced) != 1 || !forced[0] {
		t.Errorf("force_ocr = %v, want true for an image", forced)
	}
}

// TestAnImageIsConvertedWithDocling covers #270 end to end: an uploaded PNG
// or JPEG has no text anydoc could read, so it goes straight to the fake
// docling-serve with force_ocr, its Markdown becomes the parsed text, and the
// Document records docling as its parser.
func TestAnImageIsConvertedWithDocling(t *testing.T) {
	docling, submissions := fakeDoclingServe(t)
	tr := startWith(t,
		"TRELIS_PARSING_DOCLING_BASE_URL="+docling.URL,
		"TRELIS_PARSING_DOCLING_POLL_INTERVAL=10ms",
		"TRELIS_PARSING_DOCLING_TIMEOUT=30s",
	)
	alice := tr.principalKey(t, "alice")
	cases := []struct {
		name     string
		fileName string
		content  []byte
	}{
		{name: "png", fileName: "page.png", content: tinyPNG(t)},
		{name: "jpeg", fileName: "photo.jpg", content: tinyJPEG(t)},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			id := tr.uploadBytes(t, alice, tc.fileName, tc.content)
			doc := tr.waitForIngest(t, alice, id)
			if doc.ParseStatus != "completed" {
				t.Fatalf("parse_status = %q (%q), want completed", doc.ParseStatus, doc.ParseError)
			}
			if doc.Parser == nil || *doc.Parser != "docling" {
				t.Errorf("parser = %v, want docling", doc.Parser)
			}

			contents := tr.chunkContents(t, id)
			if len(contents) == 0 {
				t.Fatal("no readable Chunks stored for the image")
			}
			joined := strings.ToLower(strings.Join(contents, "\n"))
			if !strings.Contains(joined, "scanned invoice") {
				t.Errorf("Chunks = %q, want the OCR text", contents)
			}
			for chunkID, pages := range tr.chunkPages(t, id) {
				if !slices.Equal(pages, []int{1}) {
					t.Errorf("Chunk %s pages = %v, want [1] from the layout", chunkID, pages)
				}
			}
		})
	}

	got := submissions.ForcedOCR()
	if len(got) != len(cases) {
		t.Fatalf("docling submissions = %d, want one per image", len(got))
	}
	for i, forced := range got {
		if !forced {
			t.Errorf("submission %d force_ocr = false, want true for an image", i+1)
		}
	}
}
