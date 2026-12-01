package docling

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/phongnd2802/trelis/internal/types"
)

func TestConverterAlignsTheResultAndNamesDocling(t *testing.T) {
	fake := newFakeDocling(t)
	fake.result["document"] = map[string]any{
		"md_content": "Hello world.",
		"json_content": map[string]any{
			"body": map[string]any{"children": []any{map[string]any{"$ref": "#/texts/0"}}},
			"texts": []any{map[string]any{
				"label": "text", "text": "Hello world.",
				"prov": []any{map[string]any{
					"page_no": 1,
					"bbox":    map[string]any{"l": 1, "t": 2, "r": 3, "b": 4, "coord_origin": "TOPLEFT"},
				}},
			}},
		},
	}
	client := newTestClient(t, fake)
	converter := NewConverter(client)

	if converter.Name() != types.DocumentParserDocling {
		t.Errorf("Name() = %q, want %q", converter.Name(), types.DocumentParserDocling)
	}
	result, err := converter.Convert(context.Background(), types.ConversionRequest{
		FileName: "source.pdf", Content: []byte("%PDF"),
	}, func() {})
	if err != nil {
		t.Fatalf("Convert: %v", err)
	}
	if result.Markdown != "Hello world." {
		t.Errorf("Markdown = %q, want the conversion's", result.Markdown)
	}
	var entries []types.LayoutEntry
	if err := json.Unmarshal(result.Layout, &entries); err != nil {
		t.Fatalf("layout %s: %v", result.Layout, err)
	}
	if len(entries) != 1 || entries[0].Page != 1 || entries[0].Start != 0 || entries[0].End != 12 {
		t.Errorf("layout = %+v, want the one aligned text item", entries)
	}
}

func TestConverterMapsARejectionToTheParseReason(t *testing.T) {
	fake := newFakeDocling(t)
	fake.submitCode = 400
	fake.body = "not today"
	converter := NewConverter(newTestClient(t, fake))

	_, err := converter.Convert(context.Background(), types.ConversionRequest{
		FileName: "source.pdf", Content: []byte("%PDF"),
	}, func() {})
	var unparseable *types.UnparseableError
	if !errors.As(err, &unparseable) {
		t.Fatalf("Convert = %v, want *types.UnparseableError", err)
	}
	if unparseable.Reason != "the Source File could not be parsed" {
		t.Errorf("reason = %q, want the stored reason", unparseable.Reason)
	}
	if !errors.Is(err, ErrRejected) {
		t.Errorf("Convert error = %v, want the rejection kept", err)
	}
	if strings.Contains(err.Error(), "not today") {
		t.Errorf("error %q carries the response body", err)
	}
}

func TestConverterReturnsBlankMarkdownWithAnEmptyLayout(t *testing.T) {
	fake := newFakeDocling(t)
	fake.result["document"] = map[string]any{
		"md_content": "",
		"json_content": map[string]any{
			"body": map[string]any{"children": []any{}},
		},
	}
	converter := NewConverter(newTestClient(t, fake))

	result, err := converter.Convert(context.Background(), types.ConversionRequest{
		FileName: "scan.png", Content: []byte("\x89PNG\r\n\x1a\n"),
	}, func() {})
	if err != nil {
		t.Fatalf("Convert = %v, want a blank conversion to succeed", err)
	}
	if result.Markdown != "" {
		t.Errorf("Markdown = %q, want empty", result.Markdown)
	}
	var entries []types.LayoutEntry
	if err := json.Unmarshal(result.Layout, &entries); err != nil {
		t.Fatalf("layout %s: %v", result.Layout, err)
	}
	if len(entries) != 0 {
		t.Errorf("layout = %+v, want no entries for blank Markdown", entries)
	}
}

func TestConverterMapsADoclingLimitFailureToTheParseReason(t *testing.T) {
	cases := []struct {
		name string
		fake func(*fakeDocling)
	}{
		{
			name: "task failure",
			fake: func(f *fakeDocling) { f.pollStatuses = []string{"failure"} },
		},
		{
			name: "result failure",
			fake: func(f *fakeDocling) { f.result["status"] = "failure" },
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fake := newFakeDocling(t)
			tc.fake(fake)
			converter := NewConverter(newTestClient(t, fake))

			_, err := converter.Convert(context.Background(), types.ConversionRequest{
				FileName: "scan.png", Content: []byte("\x89PNG\r\n\x1a\n"),
			}, func() {})
			var unparseable *types.UnparseableError
			if !errors.As(err, &unparseable) {
				t.Fatalf("Convert = %v, want *types.UnparseableError", err)
			}
			if unparseable.Reason != "the Source File could not be parsed" {
				t.Errorf("reason = %q, want the stored reason", unparseable.Reason)
			}
			if !errors.Is(err, ErrRejected) {
				t.Errorf("Convert = %v, want the permanent rejection kept", err)
			}
			if errors.Is(err, ErrUnavailable) {
				t.Errorf("Convert = %v, want no retry for a Docling limit", err)
			}
		})
	}
}

func TestConverterKeepsARetryableFailureRetryable(t *testing.T) {
	fake := newFakeDocling(t)
	fake.statusCode = 503
	converter := NewConverter(newTestClient(t, fake))

	_, err := converter.Convert(context.Background(), types.ConversionRequest{
		FileName: "source.pdf", Content: []byte("%PDF"),
	}, func() {})
	if !errors.Is(err, ErrUnavailable) {
		t.Fatalf("Convert = %v, want ErrUnavailable", err)
	}
	var unparseable *types.UnparseableError
	if errors.As(err, &unparseable) {
		t.Errorf("Convert = %v, want a retryable failure, not an unparseable Source File", err)
	}
}
