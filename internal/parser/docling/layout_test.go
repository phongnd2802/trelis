package docling

import (
	"strings"
	"testing"

	"github.com/phongnd2802/trelis/internal/types"
)

// alignMarkdown is the Markdown the layout tests align against. Every item
// the DoclingDocument names appears in it, apart from one that cannot be
// found.
const alignMarkdown = `# Report Title

Some **bold** text.

| Name | Value |
| --- | --- |
| Alpha | 1 |
| Beta | 2 |

Second page paragraph.

Final paragraph.
`

// alignDocument is a small DoclingDocument whose body walks texts, a table
// and a group. The last text of the group is not in alignMarkdown.
const alignDocument = `{
  "body": {"children": [
    {"$ref": "#/texts/0"},
    {"$ref": "#/texts/1"},
    {"$ref": "#/tables/0"},
    {"$ref": "#/groups/0"}
  ]},
  "groups": [
    {"children": [{"$ref": "#/texts/2"}, {"$ref": "#/texts/3"}, {"$ref": "#/texts/4"}]}
  ],
  "texts": [
    {"label": "title", "text": "Report Title",
     "prov": [{"page_no": 1, "bbox": {"l": 10, "t": 20, "r": 220, "b": 52, "coord_origin": "TOPLEFT"}}]},
    {"label": "text", "text": "Some bold text.",
     "prov": [{"page_no": 1, "bbox": {"l": 10, "t": 60, "r": 220, "b": 80, "coord_origin": "TOPLEFT"}}]},
    {"label": "section_header", "text": "Second page paragraph.",
     "prov": [{"page_no": 2, "bbox": {"l": 10, "t": 20, "r": 220, "b": 40, "coord_origin": "TOPLEFT"}}]},
    {"label": "text", "text": "Missing item",
     "prov": [{"page_no": 2, "bbox": {"l": 10, "t": 50, "r": 220, "b": 70, "coord_origin": "TOPLEFT"}}]},
    {"label": "text", "text": "Final paragraph.",
     "prov": [{"page_no": 2, "bbox": {"l": 10, "t": 80, "r": 220, "b": 100, "coord_origin": "TOPLEFT"}}]}
  ],
  "tables": [
    {"data": {"table_cells": [
        {"text": "Name", "start_row_offset_idx": 0, "end_row_offset_idx": 1, "start_col_offset_idx": 0, "end_col_offset_idx": 1},
        {"text": "Value", "start_row_offset_idx": 0, "end_row_offset_idx": 1, "start_col_offset_idx": 1, "end_col_offset_idx": 2},
        {"text": "Alpha", "start_row_offset_idx": 1, "end_row_offset_idx": 2, "start_col_offset_idx": 0, "end_col_offset_idx": 1},
        {"text": "1", "start_row_offset_idx": 1, "end_row_offset_idx": 2, "start_col_offset_idx": 1, "end_col_offset_idx": 2},
        {"text": "Beta", "start_row_offset_idx": 2, "end_row_offset_idx": 3, "start_col_offset_idx": 0, "end_col_offset_idx": 1},
        {"text": "2", "start_row_offset_idx": 2, "end_row_offset_idx": 3, "start_col_offset_idx": 1, "end_col_offset_idx": 2}
     ]},
     "prov": [{"page_no": 1, "bbox": {"l": 10, "t": 90, "r": 400, "b": 180, "coord_origin": "TOPLEFT"}}]}
  ]
}`

func TestAlignWalksTheDoclingBodyInReadingOrder(t *testing.T) {
	entries, err := Align([]byte(alignDocument), alignMarkdown)
	if err != nil {
		t.Fatalf("Align: %v", err)
	}
	if len(entries) != 5 {
		t.Fatalf("Align returned %d entries, want 5 (the unaligned item is left out): %+v", len(entries), entries)
	}
	runes := []rune(alignMarkdown)
	want := []struct {
		text string
		page int
	}{
		{"Report Title", 1},
		{"Some **bold** text.", 1},
		{"| Name | Value |\n| --- | --- |\n| Alpha | 1 |\n| Beta | 2 |", 1},
		{"Second page paragraph.", 2},
		{"Final paragraph.", 2},
	}
	for i, w := range want {
		entry := entries[i]
		if entry.Start < 0 || entry.End > len(runes) || entry.Start >= entry.End {
			t.Fatalf("entry %d offsets [%d,%d) are outside the Markdown", i, entry.Start, entry.End)
		}
		if got := string(runes[entry.Start:entry.End]); got != w.text {
			t.Errorf("entry %d = %q, want %q", i, got, w.text)
		}
		if entry.Page != w.page {
			t.Errorf("entry %d page = %d, want %d", i, entry.Page, w.page)
		}
	}
	if entries[0].BBox != (types.LayoutBBox{L: 10, T: 20, R: 220, B: 52, CoordOrigin: "TOPLEFT"}) {
		t.Errorf("title bbox = %+v, want the first prov's", entries[0].BBox)
	}
	for i := 1; i < len(entries); i++ {
		if entries[i].Start < entries[i-1].Start {
			t.Errorf("entry %d starts at %d, before entry %d at %d; want reading order",
				i, entries[i].Start, i-1, entries[i-1].Start)
		}
	}
}

func TestAlignFoldsMarkdownEscapesAndWhitespace(t *testing.T) {
	document := `{
      "body": {"children": [{"$ref": "#/texts/0"}, {"$ref": "#/texts/1"}]},
      "texts": [
        {"label": "text", "text": "1. Spaced out",
         "prov": [{"page_no": 1, "bbox": {"l": 1, "t": 2, "r": 3, "b": 4}}]},
        {"label": "text", "text": "under_score",
         "prov": [{"page_no": 1, "bbox": {"l": 1, "t": 2, "r": 3, "b": 4}}]}
      ]
    }`
	markdown := "1\\.  Spaced   out\n\nunder\\_score\n"
	entries, err := Align([]byte(document), markdown)
	if err != nil {
		t.Fatalf("Align: %v", err)
	}
	if len(entries) != 2 {
		t.Fatalf("Align returned %d entries, want 2: %+v", len(entries), entries)
	}
	runes := []rune(markdown)
	if got := string(runes[entries[0].Start:entries[0].End]); got != "1\\.  Spaced   out" {
		t.Errorf("first entry = %q, want the escaped, spaced line", got)
	}
	if got := string(runes[entries[1].Start:entries[1].End]); got != "under\\_score" {
		t.Errorf("second entry = %q, want the escaped underscore", got)
	}
}

func TestAlignSkipsAnItemFoundBeforeTheCursor(t *testing.T) {
	document := `{
      "body": {"children": [{"$ref": "#/texts/0"}, {"$ref": "#/texts/1"}, {"$ref": "#/texts/2"}]},
      "texts": [
        {"label": "text", "text": "Repeat",
         "prov": [{"page_no": 1, "bbox": {"l": 1, "t": 2, "r": 3, "b": 4}}]},
        {"label": "text", "text": "Between",
         "prov": [{"page_no": 1, "bbox": {"l": 1, "t": 2, "r": 3, "b": 4}}]},
        {"label": "text", "text": "Repeat",
         "prov": [{"page_no": 1, "bbox": {"l": 1, "t": 2, "r": 3, "b": 4}}]}
      ]
    }`
	markdown := "Repeat\n\nBetween\n\nRepeat\n"
	entries, err := Align([]byte(document), markdown)
	if err != nil {
		t.Fatalf("Align: %v", err)
	}
	if len(entries) != 3 {
		t.Fatalf("Align returned %d entries, want 3", len(entries))
	}
	if entries[0].Start != 0 || entries[2].Start <= entries[1].Start {
		t.Errorf("entries = %+v, want the second Repeat matched after Between", entries)
	}
}

func TestAlignSkipsAnItemWithoutProvenance(t *testing.T) {
	document := `{
      "body": {"children": [{"$ref": "#/texts/0"}, {"$ref": "#/texts/1"}]},
      "texts": [
        {"label": "text", "text": "No page", "prov": []},
        {"label": "text", "text": "Has page",
         "prov": [{"page_no": 3, "bbox": {"l": 1, "t": 2, "r": 3, "b": 4}}]}
      ]
    }`
	entries, err := Align([]byte(document), "No page\n\nHas page\n")
	if err != nil {
		t.Fatalf("Align: %v", err)
	}
	if len(entries) != 1 || entries[0].Page != 3 {
		t.Fatalf("entries = %+v, want only the item with provenance on page 3", entries)
	}
}

func TestAlignUsesTheFirstProvenance(t *testing.T) {
	document := `{
      "body": {"children": [{"$ref": "#/texts/0"}]},
      "texts": [
        {"label": "text", "text": "Across pages",
         "prov": [
           {"page_no": 4, "bbox": {"l": 1, "t": 2, "r": 3, "b": 4, "coord_origin": "BOTTOMLEFT"}},
           {"page_no": 5, "bbox": {"l": 9, "t": 9, "r": 9, "b": 9}}
         ]}
      ]
    }`
	entries, err := Align([]byte(document), "Across pages\n")
	if err != nil {
		t.Fatalf("Align: %v", err)
	}
	if len(entries) != 1 || entries[0].Page != 4 ||
		entries[0].BBox.CoordOrigin != "BOTTOMLEFT" {
		t.Fatalf("entries = %+v, want the first provenance entry", entries)
	}
}

func TestAlignSkipsAMissingReference(t *testing.T) {
	document := `{
      "body": {"children": [{"$ref": "#/texts/9"}, {"$ref": "#/texts/0"}]},
      "texts": [
        {"label": "text", "text": "Found",
         "prov": [{"page_no": 1, "bbox": {"l": 1, "t": 2, "r": 3, "b": 4}}]}
      ]
    }`
	entries, err := Align([]byte(document), "Found\n")
	if err != nil {
		t.Fatalf("Align: %v", err)
	}
	if len(entries) != 1 {
		t.Fatalf("entries = %+v, want the missing reference skipped", entries)
	}
}

func TestAlignHandlesAnEmptyDocument(t *testing.T) {
	entries, err := Align([]byte(`{"body": {"children": []}}`), "")
	if err != nil {
		t.Fatalf("Align: %v", err)
	}
	if len(entries) != 0 {
		t.Errorf("entries = %+v, want none", entries)
	}
}

func TestAlignRejectsInvalidDocumentJSON(t *testing.T) {
	if _, err := Align([]byte("not json"), "text"); err == nil ||
		!strings.Contains(err.Error(), "layout") {
		t.Fatalf("Align(bad JSON) = %v, want a layout error", err)
	}
}

func TestAlignMatchesLiteralMarkerCharactersInItemText(t *testing.T) {
	document := `{
      "body": {"children": [
        {"$ref": "#/texts/0"}, {"$ref": "#/texts/1"}, {"$ref": "#/texts/2"}
      ]},
      "texts": [
        {"label": "text", "text": "C#", "prov": [{"page_no": 1, "bbox": {"l": 1, "t": 2, "r": 3, "b": 4}}]},
        {"label": "text", "text": "a*b", "prov": [{"page_no": 1, "bbox": {"l": 1, "t": 2, "r": 3, "b": 4}}]},
        {"label": "text", "text": "snake_case", "prov": [{"page_no": 1, "bbox": {"l": 1, "t": 2, "r": 3, "b": 4}}]}
      ]
    }`
	markdown := "C#\n\na*b\n\nsnake_case\n"
	entries, err := Align([]byte(document), markdown)
	if err != nil {
		t.Fatalf("Align: %v", err)
	}
	if len(entries) != 3 {
		t.Fatalf("Align returned %d entries, want 3: %+v", len(entries), entries)
	}
	runes := []rune(markdown)
	for i, want := range []string{"C#", "a*b", "snake_case"} {
		if got := string(runes[entries[i].Start:entries[i].End]); got != want {
			t.Errorf("entry %d = %q, want %q", i, got, want)
		}
	}
}
