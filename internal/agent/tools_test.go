package agent

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/phongnd2802/trelis/internal/application/repository"
	"github.com/phongnd2802/trelis/internal/types"
	"github.com/phongnd2802/trelis/internal/types/interfaces"
)

// recordingRetrieval answers a fixed result and records the request and the
// Principal it ran as.
type recordingRetrieval struct {
	result    *types.RetrievalResult
	err       error
	requests  []*types.RetrievalRequest
	principal *types.Principal
}

func (r *recordingRetrieval) CheckConfig(*types.RetrievalRequest) error { return nil }

func (r *recordingRetrieval) Retrieve(ctx context.Context, req *types.RetrievalRequest) (*types.RetrievalResult, error) {
	r.requests = append(r.requests, req)
	if principal, ok := types.PrincipalFromContext(ctx); ok {
		r.principal = &principal
	}
	return r.result, r.err
}

// recordingChunkReader answers a fixed Chunk list and records each call.
type recordingChunkReader struct {
	chunks []*types.Chunk
	err    error
	calls  []struct {
		principal, document uuid.UUID
		fromSeq, limit      int
	}
}

func (r *recordingChunkReader) GetReadableChunk(context.Context, uuid.UUID, uuid.UUID) (*types.Chunk, error) {
	return nil, errors.New("not used")
}

func (r *recordingChunkReader) ListReadableDocumentChunks(_ context.Context, principalID, documentID uuid.UUID,
	fromSeq, limit int,
) ([]*types.Chunk, error) {
	r.calls = append(r.calls, struct {
		principal, document uuid.UUID
		fromSeq, limit      int
	}{principalID, documentID, fromSeq, limit})
	return r.chunks, r.err
}

// principalContext is a context asking as the given Principal.
func principalContext(id uuid.UUID) context.Context {
	return types.WithPrincipal(context.Background(), types.Principal{ID: id, Name: "alice"})
}

func TestChunkSearchRunsTheRequestsRetrievalSettingsForItsQuery(t *testing.T) {
	first := source("Thuế TNCN là thuế thu nhập cá nhân.")
	retrieval := &recordingRetrieval{result: &types.RetrievalResult{
		Results:   []types.RetrievedChunk{first},
		ChatUsage: types.TokenUsage{PromptTokens: 4, CompletionTokens: 1, TotalTokens: 5},
	}}
	tool := NewChunkSearchTool(retrieval)
	topK := 7
	config := &types.RetrievalConfig{Techniques: []types.RetrievalTechnique{types.RetrievalTechniqueBM25}}
	principalID := uuid.New()

	result, err := tool.Call(principalContext(principalID), types.AgentToolCall{
		Arguments:       json.RawMessage(`{"query":"  thuế TNCN  "}`),
		TopK:            &topK,
		RetrievalConfig: config,
	})
	if err != nil {
		t.Fatalf("Call: %v", err)
	}
	if len(retrieval.requests) != 1 {
		t.Fatalf("retrieval calls = %d, want one", len(retrieval.requests))
	}
	got := retrieval.requests[0]
	if got.Query != "thuế TNCN" || got.TopK != &topK || got.RetrievalConfig != config {
		t.Errorf("retrieval request = %+v, want the tool's query with the request's top_k and config", got)
	}
	if retrieval.principal == nil || retrieval.principal.ID != principalID {
		t.Errorf("retrieval ran as %+v, want the caller in ctx", retrieval.principal)
	}
	if len(result.Sources) != 1 || result.Sources[0].ChunkID != first.ChunkID {
		t.Errorf("sources = %+v, want the retrieval result's Chunks", result.Sources)
	}
	if want := (types.TokenUsage{PromptTokens: 4, CompletionTokens: 1, TotalTokens: 5}); result.Usage != want {
		t.Errorf("usage = %+v, want the retrieval's chat usage %+v", result.Usage, want)
	}
}

func TestChunkSearchRejectsABlankQuery(t *testing.T) {
	tool := NewChunkSearchTool(&recordingRetrieval{})

	for name, arguments := range map[string]string{
		"missing":       `{}`,
		"blank":         `{"query":"   "}`,
		"not an object": `"query"`,
	} {
		_, err := tool.Call(context.Background(), types.AgentToolCall{Arguments: json.RawMessage(arguments)})
		var toolErr *types.AgentToolError
		if !errors.As(err, &toolErr) || toolErr.Message == "" {
			t.Errorf("%s: Call = %v, want a tool error the model can read", name, err)
		}
	}
}

func TestDocumentReadDefaultsAndCapsItsWindow(t *testing.T) {
	documentID := uuid.New()
	first := &types.Chunk{ID: uuid.New(), DocumentID: documentID, Seq: 2, Content: "Điều 3."}
	second := &types.Chunk{ID: uuid.New(), DocumentID: documentID, Seq: 3, Content: "Điều 4."}
	reader := &recordingChunkReader{chunks: []*types.Chunk{first, second}}
	tool := NewDocumentReadTool(reader)
	principalID := uuid.New()

	result, err := tool.Call(principalContext(principalID), types.AgentToolCall{
		Arguments: json.RawMessage(`{"document_id":"` + documentID.String() + `"}`),
	})
	if err != nil {
		t.Fatalf("Call: %v", err)
	}
	if len(reader.calls) != 1 {
		t.Fatalf("chunk reads = %d, want one", len(reader.calls))
	}
	if got := reader.calls[0]; got.principal != principalID || got.document != documentID ||
		got.fromSeq != 0 || got.limit != 5 {
		t.Errorf("read = %+v, want from_seq 0 and the default limit 5", got)
	}
	if len(result.Sources) != 2 || result.Sources[0].ChunkID != first.ID ||
		result.Sources[1].ChunkID != second.ID {
		t.Errorf("sources = %+v, want the Document's Chunks in seq order", result.Sources)
	}

	// An explicit window passes through, and a limit over 20 is capped.
	if _, err := tool.Call(principalContext(principalID), types.AgentToolCall{
		Arguments: json.RawMessage(`{"document_id":"` + documentID.String() + `","from_seq":4,"limit":50}`),
	}); err != nil {
		t.Fatalf("Call with a window: %v", err)
	}
	if got := reader.calls[1]; got.fromSeq != 4 || got.limit != 20 {
		t.Errorf("read = %+v, want from_seq 4 and the capped limit 20", got)
	}
}

func TestDocumentReadRejectsBadArguments(t *testing.T) {
	tool := NewDocumentReadTool(&recordingChunkReader{})

	for name, arguments := range map[string]string{
		"missing document_id": `{}`,
		"malformed id":        `{"document_id":"not-a-uuid"}`,
		"negative from_seq":   `{"document_id":"` + uuid.NewString() + `","from_seq":-1}`,
		"zero limit":          `{"document_id":"` + uuid.NewString() + `","limit":0}`,
		"negative limit":      `{"document_id":"` + uuid.NewString() + `","limit":-2}`,
	} {
		_, err := tool.Call(context.Background(), types.AgentToolCall{Arguments: json.RawMessage(arguments)})
		var toolErr *types.AgentToolError
		if !errors.As(err, &toolErr) || toolErr.Message == "" {
			t.Errorf("%s: Call = %v, want a tool error the model can read", name, err)
		}
	}
}

func TestDocumentReadAnUnknownAndAnUnreadableDocumentFailTheSameWay(t *testing.T) {
	reader := &recordingChunkReader{err: repository.ErrDocumentNotFound}
	tool := NewDocumentReadTool(reader)

	var messages []string
	for _, documentID := range []uuid.UUID{uuid.New(), uuid.New()} {
		_, err := tool.Call(principalContext(uuid.New()), types.AgentToolCall{
			Arguments: json.RawMessage(`{"document_id":"` + documentID.String() + `"}`),
		})
		var toolErr *types.AgentToolError
		if !errors.As(err, &toolErr) {
			t.Fatalf("Call(%s) = %v, want a tool error", documentID, err)
		}
		messages = append(messages, toolErr.Message)
	}
	if !slices.Equal(messages, []string{"document not found", "document not found"}) {
		t.Errorf("messages = %v, want the same document-not-found answer for both", messages)
	}
}

func TestToolDescriptionsAndSchemasNameWhatTheyTake(t *testing.T) {
	tools := []interfaces.AgentTool{
		NewChunkSearchTool(&recordingRetrieval{}),
		NewDocumentReadTool(&recordingChunkReader{}),
	}
	if got := []string{tools[0].Name(), tools[1].Name()}; !slices.Equal(got, []string{ToolChunkSearch, ToolDocumentRead}) {
		t.Errorf("names = %v", got)
	}
	for _, tool := range tools {
		if tool.Description() == "" || !json.Valid(tool.Parameters()) {
			t.Errorf("%s description or parameters invalid: %q %s", tool.Name(), tool.Description(), tool.Parameters())
		}
	}
	if !strings.Contains(string(tools[1].Parameters()), "document_id") {
		t.Errorf("document_read parameters = %s, want document_id", tools[1].Parameters())
	}
}
