package service

import (
	"encoding/json"
	"slices"
	"testing"

	"github.com/google/uuid"

	"github.com/phongnd2802/trelis/internal/config"
	"github.com/phongnd2802/trelis/internal/models/api"
	"github.com/phongnd2802/trelis/internal/models/chat"
	"github.com/phongnd2802/trelis/internal/models/modeltest"
	"github.com/phongnd2802/trelis/internal/tracing"
	"github.com/phongnd2802/trelis/internal/tracing/spantest"
	"github.com/phongnd2802/trelis/internal/types"
)

func TestTheRetrieveSpanRecordsTheQueryRewriteAndResults(t *testing.T) {
	recorder := spantest.Capture(t)
	principalID := uuid.MustParse("0190d2a8-0000-7000-8000-0000000000a1")
	docID := uuid.MustParse("0190d2a8-0000-7000-8000-0000000000b1")
	chunkID := uuid.MustParse("0190d2a8-0000-7000-8000-000000000001")

	docs := &fakeReadableDocuments{readable: []uuid.UUID{docID}}
	chunks := &fakeChunkSearch{bm25Matches: []*types.ChunkMatch{{
		Chunk: &types.Chunk{ID: chunkID, DocumentID: docID, Seq: 0, Content: "chunk-content-marker"},
		Score: 2,
	}}}
	rewriter := &fakeGenerator{model: "test-chat", reply: &types.ChatResponse{Content: "Thuế TNCN năm 2024"}}
	retrieval := NewRetrievalService(docs, chunks, nil, nil, rewriter)

	if _, err := retrieval.Retrieve(callerContext(principalID),
		rewriteRequest("và năm 2024 thì sao?", oneRewriteHistory())); err != nil {
		t.Fatalf("Retrieve: %v", err)
	}

	spans := recorder.Ended()
	span, ok := spantest.Find(spans, "retrieve")
	if !ok {
		t.Fatalf("no span named retrieve among %d spans", len(spans))
	}

	var input struct {
		Query string `json:"query"`
	}
	attributeJSON(t, span, "langfuse.observation.input", &input)
	if input.Query != "và năm 2024 thì sao?" {
		t.Errorf("retrieve input = %q, want the raw question", input.Query)
	}

	var output struct {
		Query          string  `json:"query"`
		RewrittenQuery *string `json:"rewritten_query"`
		Results        []struct {
			ChunkID uuid.UUID `json:"chunk_id"`
			Score   float64   `json:"score"`
		} `json:"results"`
	}
	attributeJSON(t, span, "langfuse.observation.output", &output)
	if output.Query != "Thuế TNCN năm 2024" {
		t.Errorf("retrieve output query = %q, want the searched query", output.Query)
	}
	if output.RewrittenQuery == nil || *output.RewrittenQuery != "Thuế TNCN năm 2024" {
		t.Errorf("retrieve output rewritten query = %v, want the rewrite", output.RewrittenQuery)
	}
	if len(output.Results) != 1 || output.Results[0].ChunkID != chunkID || output.Results[0].Score != 2 {
		t.Errorf("retrieve output results = %+v, want the one Chunk and its score", output.Results)
	}

	techniques, ok := spantest.Attribute(span, "trelis.retrieval.techniques")
	if !ok || !slices.Contains(techniques.AsStringSlice(), string(types.RetrievalTechniqueBM25)) {
		t.Errorf("techniques = %v (present %v), want bm25", techniques.AsStringSlice(), ok)
	}
	spantest.AssertNoContent(t, spans, "chunk-content-marker")
}

// Ensure an empty result list is an empty JSON array rather than null.
func TestTheRetrieveSpanRecordsAnEmptyResultList(t *testing.T) {
	recorder := spantest.Capture(t)
	docs := &fakeReadableDocuments{}
	retrieval := NewRetrievalService(docs, &fakeChunkSearch{}, nil, nil, nil)
	req := &types.RetrievalRequest{
		Query:           "nothing matches",
		TopK:            intPointer(5),
		RetrievalConfig: &types.RetrievalConfig{Techniques: []types.RetrievalTechnique{types.RetrievalTechniqueBM25}},
	}

	if _, err := retrieval.Retrieve(callerContext(uuid.New()), req); err != nil {
		t.Fatalf("Retrieve: %v", err)
	}

	span, ok := spantest.Find(recorder.Ended(), "retrieve")
	if !ok {
		t.Fatal("no span named retrieve")
	}
	raw, ok := spantest.Attribute(span, "langfuse.observation.output")
	if !ok {
		t.Fatal("retrieve span has no output")
	}
	var output map[string]json.RawMessage
	if err := json.Unmarshal([]byte(raw.AsString()), &output); err != nil {
		t.Fatalf("retrieve output is not JSON: %v", err)
	}
	if got := string(output["results"]); got != "[]" {
		t.Errorf("results = %s, want []", got)
	}
}

func TestTheRetrieveAndRewriteSpansCarryNoContentWhenCaptureIsOff(t *testing.T) {
	restore := tracing.ConfigureContent(false, 262144)
	t.Cleanup(restore)
	recorder := spantest.Capture(t)

	provider := modeltest.NewFakeProvider(t)
	provider.Reply(modeltest.Any(), modeltest.Reply{Text: "Thuế TNCN năm 2024"})
	chatClient, err := chat.NewChat("models.chat", config.ChatRole{
		Protocol: api.APIOpenAICompletions,
		Endpoint: config.Endpoint{BaseURL: provider.URL(), Model: "test-chat"},
	})
	if err != nil {
		t.Fatal(err)
	}

	principalID := uuid.MustParse("0190d2a8-0000-7000-8000-0000000000a2")
	docID := uuid.MustParse("0190d2a8-0000-7000-8000-0000000000b2")
	chunkID := uuid.MustParse("0190d2a8-0000-7000-8000-000000000002")
	docs := &fakeReadableDocuments{readable: []uuid.UUID{docID}}
	chunks := &fakeChunkSearch{bm25Matches: []*types.ChunkMatch{{
		Chunk: &types.Chunk{ID: chunkID, DocumentID: docID, Seq: 0, Content: "chunk-content-marker"},
		Score: 2,
	}}}
	retrieval := NewRetrievalService(docs, chunks, nil, nil, chat.Generator(chatClient))

	if _, err := retrieval.Retrieve(callerContext(principalID),
		rewriteRequest("question-content-marker", oneRewriteHistory())); err != nil {
		t.Fatalf("Retrieve: %v", err)
	}

	spans := recorder.Ended()
	if len(spans) < 2 {
		t.Fatalf("recorded %d spans, want the retrieve span and its rewrite generation", len(spans))
	}
	assertNoContentAttributes(t, spans)
	spantest.AssertNoContent(t, spans,
		"chunk-content-marker", "question-content-marker", "Thuế TNCN năm 2024")
}
