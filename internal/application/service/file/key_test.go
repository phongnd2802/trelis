package file

import (
	"testing"

	"github.com/google/uuid"
)

func TestSourceKeyAndParseKeyRoundTrip(t *testing.T) {
	documentID, uploadID := uuid.New(), uuid.New()
	key := SourceKey(documentID, uploadID)

	if want := DocumentPrefix(documentID) + uploadID.String() + "/source"; key != want {
		t.Errorf("SourceKey = %q, want %q", key, want)
	}
	gotDocument, gotUpload, err := ParseKey(key)
	if err != nil {
		t.Fatalf("ParseKey(%q): %v", key, err)
	}
	if gotDocument != documentID || gotUpload != uploadID {
		t.Errorf("ParseKey = %s/%s, want %s/%s", gotDocument, gotUpload, documentID, uploadID)
	}
}

func TestFigureKeyNamesTheSeqAndExtUnderTheUpload(t *testing.T) {
	documentID, uploadID := uuid.New(), uuid.New()

	key := FigureKey(documentID, uploadID, 3, "png")
	if want := DocumentPrefix(documentID) + uploadID.String() + "/figures/3.png"; key != want {
		t.Errorf("FigureKey = %q, want %q", key, want)
	}
	gotDocument, gotUpload, err := ParseKey(key)
	if err != nil {
		t.Fatalf("ParseKey(%q): %v", key, err)
	}
	if gotDocument != documentID || gotUpload != uploadID {
		t.Errorf("ParseKey = %s/%s, want %s/%s", gotDocument, gotUpload, documentID, uploadID)
	}
}

func TestMarkdownKeyNamesTheParsedFileUnderTheUpload(t *testing.T) {
	documentID, uploadID := uuid.New(), uuid.New()

	key := MarkdownKey(documentID, uploadID)
	if want := DocumentPrefix(documentID) + uploadID.String() + "/parsed.md"; key != want {
		t.Errorf("MarkdownKey = %q, want %q", key, want)
	}
	gotDocument, gotUpload, err := ParseKey(key)
	if err != nil {
		t.Fatalf("ParseKey(%q): %v", key, err)
	}
	if gotDocument != documentID || gotUpload != uploadID {
		t.Errorf("ParseKey = %s/%s, want %s/%s", gotDocument, gotUpload, documentID, uploadID)
	}
}

func TestConvertedMarkdownKeyNamesTheConverterOutputUnderTheUpload(t *testing.T) {
	documentID, uploadID := uuid.New(), uuid.New()

	key := ConvertedMarkdownKey(documentID, uploadID)
	if want := DocumentPrefix(documentID) + uploadID.String() + "/converted.md"; key != want {
		t.Errorf("ConvertedMarkdownKey = %q, want %q", key, want)
	}
	gotDocument, gotUpload, err := ParseKey(key)
	if err != nil {
		t.Fatalf("ParseKey(%q): %v", key, err)
	}
	if gotDocument != documentID || gotUpload != uploadID {
		t.Errorf("ParseKey = %s/%s, want %s/%s", gotDocument, gotUpload, documentID, uploadID)
	}
}

func TestLayoutKeyNamesTheLayoutUnderTheUpload(t *testing.T) {
	documentID, uploadID := uuid.New(), uuid.New()

	key := LayoutKey(documentID, uploadID)
	if want := DocumentPrefix(documentID) + uploadID.String() + "/layout.json"; key != want {
		t.Errorf("LayoutKey = %q, want %q", key, want)
	}
	gotDocument, gotUpload, err := ParseKey(key)
	if err != nil {
		t.Fatalf("ParseKey(%q): %v", key, err)
	}
	if gotDocument != documentID || gotUpload != uploadID {
		t.Errorf("ParseKey = %s/%s, want %s/%s", gotDocument, gotUpload, documentID, uploadID)
	}
}

func TestParseKeyRejectsKeysOutsideTheLayout(t *testing.T) {
	for _, key := range []string{
		"figures/1.png",
		"documents/" + uuid.NewString() + "/source",
		"documents/not-a-document/" + uuid.NewString() + "/source",
		"documents/" + uuid.NewString() + "/not-an-upload/source",
	} {
		if _, _, err := ParseKey(key); err == nil {
			t.Errorf("ParseKey(%q) succeeded, want an error", key)
		}
	}
}
