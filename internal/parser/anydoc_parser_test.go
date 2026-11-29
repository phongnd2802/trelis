package parser

import (
	"testing"

	"github.com/phongnd2802/trelis/internal/parser/anydoc"
	"github.com/phongnd2802/trelis/internal/types"
)

func TestImageRefsFromAssetsKeepsAltAndSection(t *testing.T) {
	refs := imageRefsFromAssets([]anydoc.Asset{{
		Name:      "image-1.png",
		MediaType: "image/png",
		Data:      []byte{0x89, 'P', 'N', 'G'},
		Alt:       "Shipping chart",
		Section:   "Quarterly report",
	}})

	if len(refs) != 1 {
		t.Fatalf("imageRefsFromAssets returned %d refs, want 1", len(refs))
	}
	want := types.ImageRef{
		Filename:    "image-1.png",
		OriginalRef: "images/image-1.png",
		MimeType:    "image/png",
		ImageData:   []byte{0x89, 'P', 'N', 'G'},
		Alt:         "Shipping chart",
		Section:     "Quarterly report",
	}
	got := refs[0]
	if got.Filename != want.Filename || got.OriginalRef != want.OriginalRef ||
		got.MimeType != want.MimeType || string(got.ImageData) != string(want.ImageData) ||
		got.Alt != want.Alt || got.Section != want.Section {
		t.Errorf("ref = %+v, want %+v", got, want)
	}
}
