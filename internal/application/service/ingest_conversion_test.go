package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/phongnd2802/trelis/internal/application/repository"
	"github.com/phongnd2802/trelis/internal/application/service/file"
	"github.com/phongnd2802/trelis/internal/chunker"
	"github.com/phongnd2802/trelis/internal/types"
	"github.com/phongnd2802/trelis/internal/types/interfaces"
)

// fakeSourceConverter returns one canned conversion and records the requests
// and heartbeats it was given.
type fakeSourceConverter struct {
	name      types.DocumentParser
	result    *types.ConversionResult
	err       error
	requests  []types.ConversionRequest
	heartbeat int
}

func (f *fakeSourceConverter) Name() types.DocumentParser { return f.name }

func (f *fakeSourceConverter) Convert(_ context.Context, req types.ConversionRequest,
	heartbeat func(),
) (*types.ConversionResult, error) {
	f.requests = append(f.requests, req)
	if heartbeat != nil {
		heartbeat()
		heartbeat()
		f.heartbeat += 2
	}
	if f.err != nil {
		return nil, f.err
	}
	return f.result, nil
}

// conversionService builds an ingest service over fakes. A nil converter
// leaves the fallback disabled.
func conversionService(t *testing.T, doc *types.Document, parser *fakeDocumentParser,
	files *fakeSourceFile, converter *fakeSourceConverter,
) (*ingestService, *fakeIngestChunks, *fakeIngestEvents, *fakeIngestDocuments) {
	t.Helper()
	documents := &fakeIngestDocuments{doc: doc}
	chunks := &fakeIngestChunks{}
	events := &fakeIngestEvents{}
	opts := []IngestOption{}
	if converter != nil {
		opts = append(opts, WithSourceConverter(converter))
	}
	svc := NewIngestService(fakeIngestStore{}, documents, chunks, events, files,
		parser, nil, chunker.DefaultConfig(), opts...).(*ingestService)
	return svc, chunks, events, documents
}

// conversionDoc is one pending Document a conversion test works on.
func conversionDoc() *types.Document {
	return &types.Document{
		ID:        uuid.New(),
		UploadID:  uuid.New(),
		Title:     "scan",
		FileName:  "scan.pdf",
		FileType:  "pdf",
		ObjectKey: "documents/" + uuid.NewString() + "/source",
	}
}

func TestParseAndChunkReportsTheConversionReasonAndStoresNothing(t *testing.T) {
	for _, reason := range []types.ConversionReason{
		types.ConversionReasonScanned,
		types.ConversionReasonImage,
	} {
		t.Run(string(reason), func(t *testing.T) {
			doc := conversionDoc()
			parser := &fakeDocumentParser{err: &types.NeedsConversionError{Reason: reason}}
			files := &fakeSourceFile{content: []byte("%PDF")}
			svc, chunks, events, _ := conversionService(t, doc, parser, files, &fakeSourceConverter{
				name: types.DocumentParserDocling,
			})

			outcome, err := svc.ParseAndChunk(context.Background(), doc.ID, doc.UploadID, 1, nil)
			if err != nil {
				t.Fatalf("ParseAndChunk: %v", err)
			}
			if outcome.NeedsConversion != reason {
				t.Errorf("NeedsConversion = %q, want %q", outcome.NeedsConversion, reason)
			}
			if outcome.Chunks != 0 {
				t.Errorf("Chunks = %d, want none stored", outcome.Chunks)
			}
			if len(chunks.sets) != 0 {
				t.Errorf("ReplaceChunks ran %d times, want no Chunk set for an unconverted file", len(chunks.sets))
			}
			if len(events.inserted) != 1 || events.inserted[0].Type != types.IngestEventParseStarted {
				t.Errorf("events = %+v, want only parse_started", events.inserted)
			}
			if len(files.written) != 0 {
				t.Errorf("objects written = %v, want none", files.written)
			}
		})
	}
}

func TestParseAndChunkFailsWhenOcrIsNotConfigured(t *testing.T) {
	doc := conversionDoc()
	parser := &fakeDocumentParser{err: &types.NeedsConversionError{Reason: types.ConversionReasonAnydocError}}
	files := &fakeSourceFile{content: []byte("%PDF")}
	svc, chunks, _, _ := conversionService(t, doc, parser, files, nil)

	_, err := svc.ParseAndChunk(context.Background(), doc.ID, doc.UploadID, 1, nil)
	var unparseable *types.UnparseableError
	if !errors.As(err, &unparseable) {
		t.Fatalf("ParseAndChunk = %v, want *types.UnparseableError", err)
	}
	if unparseable.Reason != "OCR not configured" {
		t.Errorf("reason = %q, want %q", unparseable.Reason, "OCR not configured")
	}
	if len(chunks.sets) != 0 {
		t.Errorf("ReplaceChunks ran %d times, want nothing stored", len(chunks.sets))
	}
}

func TestParseAndChunkIndexesAConvertedSource(t *testing.T) {
	doc := conversionDoc()
	markdown := "Điều 1. First page.\n\nSecond page text."
	convertedKey := file.ConvertedMarkdownKey(doc.ID, doc.UploadID)
	layout := []map[string]any{
		{"start": 0, "end": 10, "page": 2},
		{"start": 10, "end": len([]rune(markdown)), "page": 1},
		// A page 0 is not a real page and must be ignored.
		{"start": 0, "end": len([]rune(markdown)), "page": 0},
	}
	layoutJSON, err := json.Marshal(layout)
	if err != nil {
		t.Fatal(err)
	}
	files := &fakeSourceFile{
		content: []byte("the Source File's bytes are not this Markdown"),
		objects: map[string][]byte{
			convertedKey:                         []byte(markdown),
			file.LayoutKey(doc.ID, doc.UploadID): layoutJSON,
		},
	}
	parser := &fakeDocumentParser{err: errors.New("the parser must not run in converted mode")}
	svc, chunks, events, documents := conversionService(t, doc, parser, files, nil)

	outcome, err := svc.ParseAndChunk(context.Background(), doc.ID, doc.UploadID, 2,
		&types.ConvertedSource{Converter: types.DocumentParserDocling, Key: convertedKey})
	if err != nil {
		t.Fatalf("ParseAndChunk(converted): %v", err)
	}
	if outcome.NeedsConversion != "" || outcome.Chunks == 0 {
		t.Fatalf("outcome = %+v, want stored Chunks", outcome)
	}
	if len(chunks.sets) != 1 {
		t.Fatalf("ReplaceChunks ran %d times, want once", len(chunks.sets))
	}
	set := chunks.sets[0]
	if got, want := files.written[file.MarkdownKey(doc.ID, doc.UploadID)], []byte(markdown); !bytes.Equal(got, want) {
		t.Errorf("parsed Markdown = %q, want the converted Markdown unchanged", got)
	}
	if documents.parser == nil || *documents.parser != types.DocumentParserDocling {
		t.Errorf("recorded parser = %v, want docling", documents.parser)
	}
	for i, chunk := range set.Chunks {
		if len(chunk.Pages) == 0 {
			t.Errorf("Chunk %d has no pages, want the layout's pages", i)
		}
	}
	crossing := 0
	for _, chunk := range set.Chunks {
		if chunk.StartOffset < 10 && chunk.EndOffset > 10 {
			crossing++
			want := []int{1, 2}
			if len(chunk.Pages) != len(want) || chunk.Pages[0] != want[0] || chunk.Pages[1] != want[1] {
				t.Errorf("Chunk [%d,%d) pages = %v, want %v",
					chunk.StartOffset, chunk.EndOffset, chunk.Pages, want)
			}
		}
	}
	if crossing == 0 {
		t.Fatalf("no Chunk crosses the page break at rune 10: %+v", set.Chunks)
	}
	if len(events.inserted) != 2 || events.inserted[1].Type != types.IngestEventParseFinished {
		t.Errorf("events = %+v, want parse_started and parse_finished", events.inserted)
	}
}

// TestParseAndChunkFailsWhenAnImageOcrFindsNoText covers an image whose
// conversion succeeds but carries no text: it fails as unparseable and stores
// nothing, exactly as an empty Document does.
func TestParseAndChunkFailsWhenAnImageOcrFindsNoText(t *testing.T) {
	doc := conversionDoc()
	doc.FileType = "png"
	convertedKey := file.ConvertedMarkdownKey(doc.ID, doc.UploadID)
	files := &fakeSourceFile{
		objects: map[string][]byte{convertedKey: []byte(" \n\t\n")},
	}
	svc, chunks, _, _ := conversionService(t, doc, &fakeDocumentParser{}, files, nil)

	_, err := svc.ParseAndChunk(context.Background(), doc.ID, doc.UploadID, 2,
		&types.ConvertedSource{Converter: types.DocumentParserDocling, Key: convertedKey})
	var unparseable *types.UnparseableError
	if !errors.As(err, &unparseable) {
		t.Fatalf("ParseAndChunk = %v, want *types.UnparseableError", err)
	}
	if unparseable.Reason != "the Source File has no extractable text" {
		t.Errorf("reason = %q, want %q", unparseable.Reason, "the Source File has no extractable text")
	}
	if len(chunks.sets) != 0 {
		t.Errorf("ReplaceChunks ran %d times, want nothing stored", len(chunks.sets))
	}
	if _, ok := files.written[file.MarkdownKey(doc.ID, doc.UploadID)]; ok {
		t.Error("parsed Markdown was stored for a conversion with no text")
	}
}

func TestParseAndChunkRecordsTheParserThatRan(t *testing.T) {
	sample := readLegalSample(t)
	doc := conversionDoc()
	parser := &fakeDocumentParser{markdown: sample}
	svc, _, _, documents := conversionService(t, doc, parser, &fakeSourceFile{content: []byte("bytes")}, nil)

	if _, err := svc.ParseAndChunk(context.Background(), doc.ID, doc.UploadID, 1, nil); err != nil {
		t.Fatalf("ParseAndChunk: %v", err)
	}
	if documents.parser == nil || *documents.parser != types.DocumentParserPlaintext {
		t.Errorf("recorded parser = %v, want the parser that produced the Markdown", documents.parser)
	}
}

func TestConvertSourceWritesTheConvertedMarkdownAndLayout(t *testing.T) {
	doc := conversionDoc()
	files := &fakeSourceFile{content: []byte("source bytes")}
	converter := &fakeSourceConverter{
		name: types.DocumentParserDocling,
		result: &types.ConversionResult{
			Markdown: "# Converted\n\nText.",
			Layout:   []byte(`[{"start":0,"end":13,"page":1}]`),
		},
	}
	svc, _, _, _ := conversionService(t, doc, &fakeDocumentParser{}, files, converter)
	heartbeats := 0

	converted, err := svc.ConvertSource(context.Background(), doc.ID, doc.UploadID,
		types.ConversionReasonScanned, func() { heartbeats++ })
	if err != nil {
		t.Fatalf("ConvertSource: %v", err)
	}
	if converted.Converter != types.DocumentParserDocling {
		t.Errorf("Converter = %q, want docling", converted.Converter)
	}
	if want := file.ConvertedMarkdownKey(doc.ID, doc.UploadID); converted.Key != want {
		t.Errorf("Key = %q, want %q", converted.Key, want)
	}
	if len(converter.requests) != 1 {
		t.Fatalf("converter requests = %d, want one", len(converter.requests))
	}
	request := converter.requests[0]
	if request.FileName != doc.FileName || !bytes.Equal(request.Content, files.content) {
		t.Errorf("request = %q with %q, want the Document's Source File", request.FileName, request.Content)
	}
	if !request.ForceOCR {
		t.Error("ForceOCR = false, want true when the reason is a scan")
	}
	if heartbeats != 2 {
		t.Errorf("heartbeats = %d, want the converter's two", heartbeats)
	}
	if got, want := files.written[converted.Key], []byte("# Converted\n\nText."); !bytes.Equal(got, want) {
		t.Errorf("converted.md = %q, want %q", got, want)
	}
	if got := files.writtenTypes[converted.Key]; got != file.MarkdownContentType {
		t.Errorf("converted.md content type = %q, want %q", got, file.MarkdownContentType)
	}
	if got := files.written[file.LayoutKey(doc.ID, doc.UploadID)]; !bytes.Equal(got, converter.result.Layout) {
		t.Errorf("layout.json = %q, want %q", got, converter.result.Layout)
	}
	if got := files.writtenTypes[file.LayoutKey(doc.ID, doc.UploadID)]; got != file.LayoutContentType {
		t.Errorf("layout.json content type = %q, want %q", got, file.LayoutContentType)
	}
}

func TestConvertSourceLeavesForceOCROffAfterAnAnydocError(t *testing.T) {
	doc := conversionDoc()
	converter := &fakeSourceConverter{
		name:   types.DocumentParserDocling,
		result: &types.ConversionResult{Markdown: "text", Layout: []byte("[]")},
	}
	svc, _, _, _ := conversionService(t, doc, &fakeDocumentParser{},
		&fakeSourceFile{content: []byte("bytes")}, converter)

	if _, err := svc.ConvertSource(context.Background(), doc.ID, doc.UploadID,
		types.ConversionReasonAnydocError, func() {}); err != nil {
		t.Fatalf("ConvertSource: %v", err)
	}
	if converter.requests[0].ForceOCR {
		t.Error("ForceOCR = true, want Docling to decide after an anydoc error")
	}
}

func TestConvertSourceForcesOCROnAnImage(t *testing.T) {
	doc := conversionDoc()
	doc.FileType = "png"
	converter := &fakeSourceConverter{
		name:   types.DocumentParserDocling,
		result: &types.ConversionResult{Markdown: "text", Layout: []byte("[]")},
	}
	svc, _, _, _ := conversionService(t, doc, &fakeDocumentParser{},
		&fakeSourceFile{content: []byte("\x89PNG")}, converter)

	if _, err := svc.ConvertSource(context.Background(), doc.ID, doc.UploadID,
		types.ConversionReasonImage, func() {}); err != nil {
		t.Fatalf("ConvertSource: %v", err)
	}
	if !converter.requests[0].ForceOCR {
		t.Error("ForceOCR = false, want every page of an image OCRed")
	}
}

func TestConvertSourceReturnsARejectionUnchangedAndWritesNothing(t *testing.T) {
	doc := conversionDoc()
	rejected := types.NewUnparseableError("the Source File could not be parsed", errors.New("rejected"))
	files := &fakeSourceFile{content: []byte("bytes")}
	svc, _, _, _ := conversionService(t, doc, &fakeDocumentParser{}, files,
		&fakeSourceConverter{name: types.DocumentParserDocling, err: rejected})

	_, err := svc.ConvertSource(context.Background(), doc.ID, doc.UploadID,
		types.ConversionReasonAnydocError, func() {})
	if !errors.Is(err, rejected) {
		t.Fatalf("ConvertSource = %v, want the converter's rejection", err)
	}
	if len(files.written) != 0 {
		t.Errorf("objects written = %v, want none for a rejected conversion", files.written)
	}
}

func TestConvertSourceStopsForAGoneDocumentOrAReplacedUpload(t *testing.T) {
	t.Run("gone", func(t *testing.T) {
		doc := conversionDoc()
		svc := NewIngestService(fakeIngestStore{}, missingDocuments{}, &fakeIngestChunks{}, &fakeIngestEvents{},
			&fakeSourceFile{}, &fakeDocumentParser{}, nil, chunker.DefaultConfig(),
			WithSourceConverter(&fakeSourceConverter{name: types.DocumentParserDocling})).(*ingestService)
		_, err := svc.ConvertSource(context.Background(), doc.ID, doc.UploadID,
			types.ConversionReasonScanned, func() {})
		var missing *types.DocumentNotFoundError
		if !errors.As(err, &missing) {
			t.Fatalf("ConvertSource = %v, want *types.DocumentNotFoundError", err)
		}
	})
	t.Run("superseded", func(t *testing.T) {
		doc := conversionDoc()
		doc.UploadID = uuid.New()
		svc, _, _, _ := conversionService(t, doc, &fakeDocumentParser{}, &fakeSourceFile{},
			&fakeSourceConverter{name: types.DocumentParserDocling})
		_, err := svc.ConvertSource(context.Background(), doc.ID, uuid.New(),
			types.ConversionReasonScanned, func() {})
		var superseded *types.SupersededUploadError
		if !errors.As(err, &superseded) {
			t.Fatalf("ConvertSource = %v, want *types.SupersededUploadError", err)
		}
	})
}

// missingDocuments answers every Document read with the repository's
// not-found error.
type missingDocuments struct{ interfaces.DocumentRepository }

func (missingDocuments) GetDocumentByID(context.Context, uuid.UUID) (*types.Document, error) {
	return nil, repository.ErrDocumentNotFound
}

func TestParseAndChunkRejectsAMalformedConvertedSource(t *testing.T) {
	cases := []struct {
		name      string
		converted *types.ConvertedSource
		want      string
	}{
		{
			name:      "no converter",
			converted: &types.ConvertedSource{Key: "converted.md"},
			want:      "names no converter or key",
		},
		{
			name:      "no key",
			converted: &types.ConvertedSource{Converter: types.DocumentParserDocling},
			want:      "names no converter or key",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			doc := conversionDoc()
			svc, chunks, _, _ := conversionService(t, doc, &fakeDocumentParser{},
				&fakeSourceFile{content: []byte("bytes")}, &fakeSourceConverter{
					name: types.DocumentParserDocling,
				})
			_, err := svc.ParseAndChunk(context.Background(), doc.ID, doc.UploadID, 1, tc.converted)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("ParseAndChunk = %v, want an error containing %q", err, tc.want)
			}
			if len(chunks.sets) != 0 {
				t.Errorf("ReplaceChunks ran %d times, want nothing stored", len(chunks.sets))
			}
		})
	}
}

func TestParseAndChunkRejectsAParseResultWithoutAParser(t *testing.T) {
	doc := conversionDoc()
	svc, chunks, _, _ := conversionService(t, doc,
		&fakeDocumentParser{markdown: "# Notes\n\nText.\n", noParser: true},
		&fakeSourceFile{content: []byte("bytes")}, &fakeSourceConverter{
			name: types.DocumentParserDocling,
		})

	_, err := svc.ParseAndChunk(context.Background(), doc.ID, doc.UploadID, 1, nil)
	if err == nil || !strings.Contains(err.Error(), "named no parser") {
		t.Fatalf("ParseAndChunk = %v, want the missing parser reported", err)
	}
	if len(chunks.sets) != 0 {
		t.Errorf("ReplaceChunks ran %d times, want nothing stored", len(chunks.sets))
	}
}

func TestConvertSourceRejectsANilConverter(t *testing.T) {
	doc := conversionDoc()
	svc, _, _, _ := conversionService(t, doc, &fakeDocumentParser{}, &fakeSourceFile{}, nil)

	_, err := svc.ConvertSource(context.Background(), doc.ID, doc.UploadID,
		types.ConversionReasonScanned, func() {})
	if err == nil || !strings.Contains(err.Error(), "no Source converter configured") {
		t.Fatalf("ConvertSource = %v, want the missing converter reported", err)
	}
}
