package router

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/phongnd2802/trelis/internal/agent"
	"github.com/phongnd2802/trelis/internal/application/service"
	"github.com/phongnd2802/trelis/internal/config"
	apperrors "github.com/phongnd2802/trelis/internal/errors"
	"github.com/phongnd2802/trelis/internal/models/api"
	"github.com/phongnd2802/trelis/internal/models/chat"
	"github.com/phongnd2802/trelis/internal/models/modeltest"
	"github.com/phongnd2802/trelis/internal/types"
	"github.com/phongnd2802/trelis/internal/types/interfaces"
)

// scriptedToolCaller answers one scripted reply per Agent Answer step.
type scriptedToolCaller struct {
	replies []*types.ChatResponse
	// failCall is the 1-based call number that fails; 0 fails none.
	failCall int
	calls    int
	tools    [][]types.ToolDefinition
}

func (c *scriptedToolCaller) GenerateWithTools(_ context.Context, _ []types.ChatMessage,
	tools []types.ToolDefinition,
) (*types.ChatResponse, error) {
	c.calls++
	c.tools = append(c.tools, tools)
	if c.failCall == c.calls {
		return nil, errors.New("provider failed after the first call")
	}
	if len(c.replies) == 0 {
		return nil, context.Canceled
	}
	reply := c.replies[0]
	c.replies = c.replies[1:]
	return reply, nil
}

func (c *scriptedToolCaller) GetModelName() string { return "test-chat" }

// stubChunkReader answers document_read with a fixed Chunk list.
type stubChunkReader struct {
	chunks []*types.Chunk
	err    error
}

func (r *stubChunkReader) GetReadableChunk(context.Context, uuid.UUID, uuid.UUID) (*types.Chunk, error) {
	return nil, nil
}

func (r *stubChunkReader) ListReadableDocumentChunks(context.Context, uuid.UUID, uuid.UUID, int, int) ([]*types.Chunk, error) {
	return r.chunks, r.err
}

// newAgentAnswerRouter is the router over a real Agent Answer service with
// the given chat caller, retrieval and chunk reader.
func newAgentAnswerRouter(caller interfaces.ToolCaller, retrieval interfaces.RetrievalService,
	chunks interfaces.ChunkReader,
) http.Handler {
	registry := agent.NewRegistry(
		agent.NewChunkSearchTool(retrieval),
		agent.NewDocumentReadTool(chunks),
	)
	engine := agent.NewEngine(registry, caller, 8)
	svc := service.NewAnswerService(nil, nil, nil, nil, service.WithAgentEngine(engine))
	return newAnswerRouter(svc)
}

// agentToolReply is one scripted chunk_search call.
func agentToolReply(id, query string) *types.ChatResponse {
	return &types.ChatResponse{
		ToolCalls: []types.LLMToolCall{{
			ID: id, Type: "function",
			Function: types.FunctionCall{Name: agent.ToolChunkSearch, Arguments: `{"query":"` + query + `"}`},
		}},
		FinishReason: "tool_calls",
	}
}

// agentDocumentReadReply is one scripted document_read call.
func agentDocumentReadReply(id, documentID string) *types.ChatResponse {
	return &types.ChatResponse{
		ToolCalls: []types.LLMToolCall{{
			ID: id, Type: "function",
			Function: types.FunctionCall{Name: agent.ToolDocumentRead, Arguments: `{"document_id":"` + documentID + `"}`},
		}},
		FinishReason: "tool_calls",
	}
}

func TestAnUnknownAnswerModeIsValidation(t *testing.T) {
	h := newAnswerRouter(service.NewAnswerService(nil, nil, nil, nil))

	for _, body := range []string{
		`{"query":"who won?","mode":"deep"}`,
		`{"query":"who won?","mode":"Agent"}`,
	} {
		rec := postJSON(t, h, "/answer", body, "Bearer trelis_alice")
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("POST /answer %s = %d %s, want 400", body, rec.Code, rec.Body)
		}
		e := decode(t, rec)
		if e.Success || e.Error == nil || e.Error.Code != int(apperrors.ErrValidation) ||
			!strings.Contains(e.Error.Message, `"pipeline" or "agent"`) {
			t.Errorf("body = %s, want a validation error naming both modes", rec.Body)
		}
	}
}

func TestAgentModeWithAConversationIsValidation(t *testing.T) {
	h := newAnswerRouter(service.NewAnswerService(nil, nil, nil, nil))

	rec := postJSON(t, h, "/answer",
		`{"query":"who won?","mode":"agent","conversation_id":"0190d2a8-0000-7000-8000-0000000000c1"}`,
		"Bearer trelis_alice")
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("POST /answer = %d %s, want 400", rec.Code, rec.Body)
	}
	e := decode(t, rec)
	if e.Success || e.Error == nil || e.Error.Code != int(apperrors.ErrValidation) ||
		!strings.Contains(e.Error.Message, "conversation_id is not supported with mode agent") {
		t.Errorf("body = %s, want the agent conversation validation error", rec.Body)
	}
}

func TestAgentAnswerAnswersWithCitationsAndDebug(t *testing.T) {
	chunkID := uuid.MustParse("0190d2a8-0000-7000-8000-000000000001")
	documentID := uuid.MustParse("0190d2a8-0000-7000-8000-0000000000b1")
	retrieval := &stubRetrieval{result: &types.RetrievalResult{
		Results: []types.RetrievedChunk{{
			ChunkID: chunkID, DocumentID: documentID, Seq: 2, Content: "Thuế TNCN là thuế thu nhập cá nhân.",
			ContextHeader: "Chương I",
		}},
		ChatUsage: types.TokenUsage{PromptTokens: 1, TotalTokens: 1},
	}}
	caller := &scriptedToolCaller{replies: []*types.ChatResponse{
		agentToolReply("call_1", "thuế TNCN"),
		{
			Content:      "Thuế TNCN là thuế thu nhập cá nhân [1]. Không rõ [9].",
			FinishReason: "stop",
			Usage:        types.TokenUsage{PromptTokens: 5, CompletionTokens: 2, TotalTokens: 7},
		},
	}}
	h := newAgentAnswerRouter(caller, retrieval, &stubChunkReader{})

	rec := postJSON(t, h, "/answer",
		`{"query":"Câu hỏi khác","mode":"agent","top_k":4,"retrieval_config":{"techniques":["bm25"]},"debug":true}`,
		"Bearer trelis_alice")
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /answer = %d %s, want 200", rec.Code, rec.Body)
	}
	var got types.AnswerResult
	if err := json.Unmarshal(decode(t, rec).Data, &got); err != nil {
		t.Fatalf("data in %s is not an AnswerResult: %v", rec.Body, err)
	}
	if got.Answer != "Thuế TNCN là thuế thu nhập cá nhân [1]. Không rõ." {
		t.Errorf("answer = %q, want the valid marker kept and the out-of-range one removed", got.Answer)
	}
	if len(got.Citations) != 1 || got.Citations[0] != (types.Citation{
		Marker: 1, ChunkID: chunkID, DocumentID: documentID,
	}) {
		t.Errorf("citations = %+v, want the one surfaced source", got.Citations)
	}
	if got.FinishReason != "stop" {
		t.Errorf("finish_reason = %q, want the model's own", got.FinishReason)
	}
	if got.Debug == nil || len(got.Debug.Results) != 1 || got.Debug.Results[0].ChunkID != chunkID {
		t.Fatalf("debug = %+v, want the surfaced source Chunk", got.Debug)
	}
	var steps []string
	for _, step := range got.Debug.Trace {
		steps = append(steps, step.Step)
	}
	if want := []string{"agent_step", "tool_call", "agent_step"}; !slices.Equal(steps, want) {
		t.Errorf("trace steps = %v, want %v", steps, want)
	}
	if got.Debug.Usage.TotalTokens != 8 {
		t.Errorf("usage = %+v, want both chat calls and the retrieval call summed", got.Debug.Usage)
	}
	// chunk_search ran with the tool's query and the request's settings.
	if retrieval.got == nil || retrieval.got.Query != "thuế TNCN" ||
		retrieval.got.TopK == nil || *retrieval.got.TopK != 4 ||
		retrieval.got.RetrievalConfig == nil ||
		len(retrieval.got.RetrievalConfig.Techniques) != 1 ||
		retrieval.got.RetrievalConfig.Techniques[0] != types.RetrievalTechniqueBM25 {
		t.Errorf("retrieval got %+v, want the tool query with top_k 4 and bm25", retrieval.got)
	}
	if len(caller.tools) != 2 || len(caller.tools[0]) != 2 || len(caller.tools[1]) != 2 {
		t.Errorf("tools offered = %+v, want both tools on both steps", caller.tools)
	}
}

func TestAnAgentDocumentReadSourceCarriesScoreAndRankObjects(t *testing.T) {
	chunkID := uuid.MustParse("0190d2a8-0000-7000-8000-000000000001")
	documentID := uuid.MustParse("0190d2a8-0000-7000-8000-0000000000b1")
	caller := &scriptedToolCaller{replies: []*types.ChatResponse{
		agentDocumentReadReply("call_1", documentID.String()),
		{Content: "Alpha [1].", FinishReason: "stop"},
	}}
	h := newAgentAnswerRouter(caller, &stubRetrieval{}, &stubChunkReader{chunks: []*types.Chunk{{
		ID: chunkID, DocumentID: documentID, Seq: 2, Content: "Alpha.",
	}}})

	rec := postJSON(t, h, "/answer", `{"query":"what is alpha?","mode":"agent","debug":true}`,
		"Bearer trelis_alice")
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /answer = %d %s, want 200", rec.Code, rec.Body)
	}
	var answer struct {
		Debug *struct {
			Results []struct {
				Scores json.RawMessage `json:"scores"`
				Ranks  json.RawMessage `json:"ranks"`
			} `json:"results"`
		} `json:"debug"`
	}
	if err := json.Unmarshal(decode(t, rec).Data, &answer); err != nil {
		t.Fatalf("data in %s is not an AnswerResult: %v", rec.Body, err)
	}
	if answer.Debug == nil || len(answer.Debug.Results) != 1 {
		t.Fatalf("debug = %+v, want the one document_read source", answer.Debug)
	}
	result := answer.Debug.Results[0]
	if len(result.Scores) == 0 || string(result.Scores) == "null" {
		t.Fatalf("scores = %s, want a JSON object", result.Scores)
	}
	if len(result.Ranks) == 0 || string(result.Ranks) == "null" {
		t.Fatalf("ranks = %s, want a JSON object", result.Ranks)
	}
	var scores map[string]float64
	if err := json.Unmarshal(result.Scores, &scores); err != nil || scores == nil || len(scores) != 0 {
		t.Errorf("scores = %s, want an empty object for a Document read", result.Scores)
	}
	var ranks map[string]int
	if err := json.Unmarshal(result.Ranks, &ranks); err != nil || ranks == nil || len(ranks) != 0 {
		t.Errorf("ranks = %s, want an empty object for a Document read", result.Ranks)
	}
}

func TestAgentModeDoesNotRetrieveBeforeTheModelAsks(t *testing.T) {
	retrieval := &stubRetrieval{err: context.DeadlineExceeded}
	caller := &scriptedToolCaller{replies: []*types.ChatResponse{{
		Content: "No tools needed.", FinishReason: "stop",
	}}}
	h := newAgentAnswerRouter(caller, retrieval, &stubChunkReader{})

	rec := postJSON(t, h, "/answer", `{"query":"who won?","mode":"agent"}`, "Bearer trelis_alice")
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /answer = %d %s, want 200", rec.Code, rec.Body)
	}
	if retrieval.got != nil {
		t.Errorf("agent mode retrieved up front: %+v", retrieval.got)
	}
}

func TestAgentAnswerStreamsItsStepsBeforeTheAnswer(t *testing.T) {
	chunkID := uuid.MustParse("0190d2a8-0000-7000-8000-000000000001")
	documentID := uuid.MustParse("0190d2a8-0000-7000-8000-0000000000b1")
	retrieval := &stubRetrieval{result: &types.RetrievalResult{
		Results: []types.RetrievedChunk{{
			ChunkID: chunkID, DocumentID: documentID, Seq: 0, Content: "Alpha.",
		}},
	}}
	caller := &scriptedToolCaller{replies: []*types.ChatResponse{
		agentToolReply("call_1", "alpha"),
		{Content: "Alpha [1].", FinishReason: "stop"},
	}}
	h := newAgentAnswerRouter(caller, retrieval, &stubChunkReader{})

	rec := postAnswerWithAccept(t, h, `{"query":"what is alpha?","mode":"agent"}`,
		"text/event-stream", "Bearer trelis_alice")
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /answer = %d %s, want 200", rec.Code, rec.Body)
	}
	frames := parseSSEFrames(t, rec.Body.String())
	var events []string
	for _, frame := range frames {
		events = append(events, frame.event)
	}
	want := []string{"started", "tool_call", "tool_result", "token", "citation", "done"}
	if !slices.Equal(events, want) {
		t.Fatalf("events = %v, want %v:\n%s", events, want, rec.Body)
	}
	call := eventPayload[types.AnswerToolCallEvent](t, frames[1])
	if call.Step != 1 || call.CallID != "call_1" || call.Tool != agent.ToolChunkSearch ||
		string(call.Arguments) != `{"query":"alpha"}` {
		t.Errorf("tool_call = %+v", call)
	}
	result := eventPayload[types.AnswerToolResultEvent](t, frames[2])
	if result.CallID != "call_1" || len(result.Sources) != 1 || result.Sources[0].Marker != 1 ||
		result.Sources[0].ChunkID != chunkID || result.Error != "" {
		t.Errorf("tool_result = %+v, want source 1", result)
	}
	if token := eventPayload[types.AnswerTokenEvent](t, frames[3]); token.Text != "Alpha [1]." {
		t.Errorf("token = %q, want the answer as one event", token.Text)
	}
	citation := eventPayload[types.AnswerCitationEvent](t, frames[4])
	if citation.Marker != 1 || citation.ChunkID != chunkID || citation.DocumentID != documentID {
		t.Errorf("citation = %+v", citation)
	}
	done := eventPayload[types.AnswerDoneEvent](t, frames[5])
	if done.Answer != "Alpha [1]." || done.FinishReason != "stop" {
		t.Errorf("done = %+v", done)
	}
}

func TestAnAgentProviderRejectionOnTheFirstCallIsJSON502(t *testing.T) {
	p := modeltest.NewFakeProvider(t)
	p.FailNext(modeltest.ChatCompletions, http.StatusUnauthorized, 1)
	c, err := chat.NewChat("models.chat", config.ChatRole{
		Protocol: api.APIOpenAICompletions,
		Endpoint: config.Endpoint{BaseURL: p.URL(), Model: "test-chat"},
	})
	if err != nil {
		t.Fatal(err)
	}
	h := newAgentAnswerRouter(chat.Generator(c), &stubRetrieval{}, &stubChunkReader{})

	rec := postAnswerWithAccept(t, h, `{"query":"who won?","mode":"agent"}`,
		"text/event-stream", "Bearer trelis_alice")
	if rec.Code != http.StatusBadGateway {
		t.Fatalf("POST /answer = %d %s, want 502", rec.Code, rec.Body)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/json" {
		t.Errorf("Content-Type = %q, want the JSON error, not a stream", ct)
	}
	e := decode(t, rec)
	if e.Success || e.Error == nil || e.Error.Code != int(apperrors.ErrModelProvider) {
		t.Errorf("body = %s, want the provider-rejection envelope", rec.Body)
	}
	if strings.Contains(rec.Body.String(), "modeltest") {
		t.Errorf("body = %s, want no provider error body", rec.Body)
	}
}

func TestAgentAnswerWithoutAChatModelIsServiceUnavailable(t *testing.T) {
	h := newAnswerRouter(service.NewAnswerService(nil, nil, nil, nil))

	rec := postJSON(t, h, "/answer", `{"query":"who won?","mode":"agent"}`, "Bearer trelis_alice")
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("POST /answer = %d %s, want 503", rec.Code, rec.Body)
	}
	e := decode(t, rec)
	if e.Success || e.Error == nil || e.Error.Code != int(apperrors.ErrServiceUnavailable) ||
		!strings.Contains(e.Error.Message, "models.chat") {
		t.Errorf("body = %s, want the service-unavailable error naming models.chat", rec.Body)
	}
}

func TestAnAgentFailureAfterTheFirstCallEndsTheStreamWithTheGenericError(t *testing.T) {
	retrieval := &stubRetrieval{result: &types.RetrievalResult{
		Results: []types.RetrievedChunk{{ChunkID: uuid.New(), DocumentID: uuid.New(), Content: "Alpha."}},
	}}
	caller := &scriptedToolCaller{
		replies:  []*types.ChatResponse{agentToolReply("call_1", "alpha")},
		failCall: 2,
	}
	h := newAgentAnswerRouter(caller, retrieval, &stubChunkReader{})

	rec := postAnswerWithAccept(t, h, `{"query":"what is alpha?","mode":"agent"}`,
		"text/event-stream", "Bearer trelis_alice")
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /answer = %d %s, want an opened stream", rec.Code, rec.Body)
	}
	frames := parseSSEFrames(t, rec.Body.String())
	var events []string
	for _, frame := range frames {
		events = append(events, frame.event)
	}
	want := []string{"started", "tool_call", "tool_result", "error"}
	if !slices.Equal(events, want) {
		t.Fatalf("events = %v, want %v:\n%s", events, want, rec.Body)
	}
	failure := eventPayload[types.AnswerErrorEvent](t, frames[3])
	if failure.Message == "" || strings.Contains(failure.Message, "provider failed") {
		t.Errorf("error event = %+v, want the generic message without the cause", failure)
	}
}
