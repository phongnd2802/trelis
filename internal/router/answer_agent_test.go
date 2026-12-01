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
	messages [][]types.ChatMessage
	tools    [][]types.ToolDefinition
}

func (c *scriptedToolCaller) GenerateWithTools(_ context.Context, messages []types.ChatMessage,
	tools []types.ToolDefinition,
) (*types.ChatResponse, error) {
	c.calls++
	c.messages = append(c.messages, slices.Clone(messages))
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
	return newAgentAnswerRouterWithHistory(caller, retrieval, chunks, nil, nil, nil)
}

// newAgentAnswerRouterWithHistory is newAgentAnswerRouter with the
// Conversation repository and history compactor an agent request carrying a
// conversation_id needs.
func newAgentAnswerRouterWithHistory(caller interfaces.ToolCaller, retrieval interfaces.RetrievalService,
	chunks interfaces.ChunkReader, conversations interfaces.ConversationRepository,
	documents interfaces.DocumentRepository, compactor interfaces.HistoryCompactor,
) http.Handler {
	registry := agent.NewRegistry(
		agent.NewChunkSearchTool(retrieval),
		agent.NewDocumentReadTool(chunks),
	)
	engine := agent.NewEngine(registry, caller, 8)
	svc := service.NewAnswerService(nil, nil, conversations, documents,
		service.WithAgentEngine(engine), service.WithHistoryCompactor(compactor))
	return newAnswerRouter(svc)
}

// stubAnswerConversations stands in for the Conversation repository: one
// Conversation with fixed turns, recording every read and insert.
type stubAnswerConversations struct {
	interfaces.ConversationRepository
	conversation *types.Conversation
	turns        []types.ConversationTurn
	getErr       error
	listErr      error
	insertErr    error
	getCalls     int
	listCalls    int
	inserts      int
	gotOwner     uuid.UUID
	gotLimit     int
	inserted     []*types.ConversationTurn
}

func (s *stubAnswerConversations) CreateConversation(context.Context, uuid.UUID) (*types.Conversation, error) {
	return s.conversation, nil
}

func (s *stubAnswerConversations) GetConversation(_ context.Context, principalID, _ uuid.UUID) (*types.Conversation, error) {
	s.getCalls++
	s.gotOwner = principalID
	if s.getErr != nil {
		return nil, s.getErr
	}
	return s.conversation, nil
}

func (s *stubAnswerConversations) ListConversationTurns(context.Context,
	uuid.UUID,
) ([]types.ConversationTurn, error) {
	return s.turns, s.listErr
}

func (s *stubAnswerConversations) ListRecentConversationTurns(_ context.Context, _ uuid.UUID,
	limit int,
) ([]types.ConversationTurn, error) {
	s.listCalls++
	s.gotLimit = limit
	return s.turns, s.listErr
}

func (s *stubAnswerConversations) InsertConversationTurn(_ context.Context, _ uuid.UUID,
	turn *types.ConversationTurn,
) (*types.ConversationTurn, error) {
	s.inserts++
	s.inserted = append(s.inserted, turn)
	if s.insertErr != nil {
		return nil, s.insertErr
	}
	stored := *turn
	stored.Seq = int64(s.inserts)
	return &stored, nil
}

// stubReadableDocuments answers the readable-Document query with its fixed
// set; every other DocumentRepository method is left to the embedded nil and
// would panic if the service called it.
type stubReadableDocuments struct {
	interfaces.DocumentRepository
	readable []uuid.UUID
}

func (s *stubReadableDocuments) ListReadableDocumentIDs(context.Context, uuid.UUID) ([]uuid.UUID, error) {
	return s.readable, nil
}

// stubHistoryCompactor answers a fixed CompactedHistory.
type stubHistoryCompactor struct {
	compacted *types.CompactedHistory
	err       error
	calls     int
	got       []types.ConversationTurn
}

func (s *stubHistoryCompactor) CompactHistory(_ context.Context,
	history []types.ConversationTurn,
) (*types.CompactedHistory, error) {
	s.calls++
	s.got = slices.Clone(history)
	return s.compacted, s.err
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

func TestAgentModeWithAConversationCarriesHistoryAndRecordsTheTurn(t *testing.T) {
	conversationID := uuid.MustParse("0190d2a8-0000-7000-8000-0000000000c1")
	historyDocument := uuid.MustParse("0190d2a8-0000-7000-8000-0000000000b9")
	conversations := &stubAnswerConversations{
		conversation: &types.Conversation{ID: conversationID},
		turns: []types.ConversationTurn{{
			Seq: 1, ConversationID: conversationID, Question: "first question",
			Answer: "first answer [1].", SourceDocumentIDs: []uuid.UUID{historyDocument},
		}},
	}
	compactor := &stubHistoryCompactor{compacted: &types.CompactedHistory{
		Turns:   conversations.turns,
		Summary: "Earlier conversation summary.",
	}}
	caller := &scriptedToolCaller{replies: []*types.ChatResponse{{
		Content: "Alpha.", FinishReason: "stop",
	}}}
	h := newAgentAnswerRouterWithHistory(caller, &stubRetrieval{}, &stubChunkReader{},
		conversations, &stubReadableDocuments{readable: []uuid.UUID{historyDocument}}, compactor)

	rec := postJSON(t, h, "/answer",
		`{"query":"follow-up","mode":"agent","conversation_id":"`+conversationID.String()+`"}`,
		"Bearer trelis_alice")
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /answer = %d %s, want 200", rec.Code, rec.Body)
	}
	var got types.AnswerResult
	if err := json.Unmarshal(decode(t, rec).Data, &got); err != nil {
		t.Fatalf("data in %s is not an AnswerResult: %v", rec.Body, err)
	}
	if got.Answer != "Alpha." {
		t.Errorf("answer = %q, want the model's answer", got.Answer)
	}
	if conversations.getCalls != 1 || conversations.gotOwner != alice.ID || conversations.listCalls != 1 {
		t.Errorf("conversation reads = %d gets for %s, %d lists; want one ownership check and one history load",
			conversations.getCalls, conversations.gotOwner, conversations.listCalls)
	}
	if compactor.calls != 1 {
		t.Fatalf("compaction ran %d times, want once for the loaded history", compactor.calls)
	}
	if len(caller.messages) != 1 {
		t.Fatalf("chat calls = %d, want the final answer call", len(caller.messages))
	}
	messages := caller.messages[0]
	if len(messages) != 4 {
		t.Fatalf("first chat messages = %+v, want the system message, the history pair and the question", messages)
	}
	if messages[0].Role != types.ChatRoleSystem ||
		!strings.Contains(messages[0].Content, "Summary of the earlier conversation: Earlier conversation summary.") {
		t.Errorf("system message = %q, want the summary appended", messages[0].Content)
	}
	if messages[1].Role != types.ChatRoleUser || messages[1].Content != "first question" {
		t.Errorf("history question = %+v, want the first turn's question", messages[1])
	}
	if messages[2].Role != types.ChatRoleAssistant || messages[2].Content != "first answer." {
		t.Errorf("history answer = %+v, want its marker stripped", messages[2])
	}
	if messages[3].Role != types.ChatRoleUser || messages[3].Content != "follow-up" {
		t.Errorf("last message = %+v, want the current question", messages[3])
	}
	if conversations.inserts != 1 {
		t.Fatalf("recorded %d turns, want exactly one", conversations.inserts)
	}
	turn := conversations.inserted[0]
	if turn.Question != "follow-up" || turn.Answer != "Alpha." || turn.RewrittenQuery != nil {
		t.Errorf("recorded turn = %+v, want the raw question, cleaned answer and no rewritten query", turn)
	}
	if want := []uuid.UUID{historyDocument}; !slices.Equal(turn.SourceDocumentIDs, want) {
		t.Errorf("turn source Documents = %v, want the history's %v", turn.SourceDocumentIDs, want)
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
	want := []string{
		"started",
		"progress", "progress", "tool_call", "tool_result",
		"progress", "progress", "token", "citation", "done",
	}
	if !slices.Equal(events, want) {
		t.Fatalf("events = %v, want %v:\n%s", events, want, rec.Body)
	}
	firstThink := eventPayload[types.AnswerProgressEvent](t, frames[1])
	if firstThink.Step != types.AnswerProgressStepThink || firstThink.Status != types.AnswerProgressStatusStarted ||
		firstThink.Detail == nil || firstThink.Detail.Step != 1 {
		t.Errorf("progress 1 = %+v, want think started for step 1", firstThink)
	}
	if done := eventPayload[types.AnswerProgressEvent](t, frames[2]); done.Step != types.AnswerProgressStepThink ||
		done.Status != types.AnswerProgressStatusFinished || done.Detail == nil || done.Detail.Step != 1 {
		t.Errorf("progress 2 = %+v, want think finished keeping step 1", done)
	}
	call := eventPayload[types.AnswerToolCallEvent](t, frames[3])
	if call.Step != 1 || call.CallID != "call_1" || call.Tool != agent.ToolChunkSearch ||
		string(call.Arguments) != `{"query":"alpha"}` {
		t.Errorf("tool_call = %+v", call)
	}
	result := eventPayload[types.AnswerToolResultEvent](t, frames[4])
	if result.CallID != "call_1" || len(result.Sources) != 1 || result.Sources[0].Marker != 1 ||
		result.Sources[0].ChunkID != chunkID || result.Error != "" {
		t.Errorf("tool_result = %+v, want source 1", result)
	}
	secondThink := eventPayload[types.AnswerProgressEvent](t, frames[5])
	if secondThink.Step != types.AnswerProgressStepThink || secondThink.Status != types.AnswerProgressStatusStarted ||
		secondThink.Detail == nil || secondThink.Detail.Step != 2 {
		t.Errorf("progress 5 = %+v, want think started for step 2", secondThink)
	}
	if token := eventPayload[types.AnswerTokenEvent](t, frames[7]); token.Text != "Alpha [1]." {
		t.Errorf("token = %q, want the answer as one event", token.Text)
	}
	citation := eventPayload[types.AnswerCitationEvent](t, frames[8])
	if citation.Marker != 1 || citation.ChunkID != chunkID || citation.DocumentID != documentID {
		t.Errorf("citation = %+v", citation)
	}
	done := eventPayload[types.AnswerDoneEvent](t, frames[9])
	if done.Answer != "Alpha [1]." || done.FinishReason != "stop" {
		t.Errorf("done = %+v", done)
	}
}

func TestAnAgentProviderRejectionOnTheFirstCallEndsTheStreamWithItsRoleMessage(t *testing.T) {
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
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /answer = %d %s, want an opened stream", rec.Code, rec.Body)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "text/event-stream" {
		t.Fatalf("Content-Type = %q, want the SSE stream", ct)
	}
	frames := parseSSEFrames(t, rec.Body.String())
	var events []string
	for _, frame := range frames {
		events = append(events, frame.event)
	}
	want := []string{"started", "progress", "progress", "error"}
	if !slices.Equal(events, want) {
		t.Fatalf("events = %v, want %v:\n%s", events, want, rec.Body)
	}
	think := eventPayload[types.AnswerProgressEvent](t, frames[1])
	if think.Step != types.AnswerProgressStepThink || think.Status != types.AnswerProgressStatusStarted ||
		think.Detail == nil || think.Detail.Step != 1 {
		t.Errorf("progress 1 = %+v, want think started for step 1", think)
	}
	if failed := eventPayload[types.AnswerProgressEvent](t, frames[2]); failed.Step != types.AnswerProgressStepThink ||
		failed.Status != types.AnswerProgressStatusFailed ||
		failed.Detail == nil || failed.Detail.Step != 1 {
		t.Errorf("progress 2 = %+v, want think failed keeping step 1", failed)
	}
	failure := eventPayload[types.AnswerErrorEvent](t, frames[3])
	if want := "the chat model provider rejected the call (HTTP 401)"; failure.Message != want {
		t.Errorf("message = %q, want %q", failure.Message, want)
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
	want := []string{
		"started",
		"progress", "progress", "tool_call", "tool_result",
		"progress", "progress", "error",
	}
	if !slices.Equal(events, want) {
		t.Fatalf("events = %v, want %v:\n%s", events, want, rec.Body)
	}
	if failed := eventPayload[types.AnswerProgressEvent](t, frames[6]); failed.Step != types.AnswerProgressStepThink ||
		failed.Status != types.AnswerProgressStatusFailed ||
		failed.Detail == nil || failed.Detail.Step != 2 {
		t.Errorf("progress 6 = %+v, want think failed keeping step 2", failed)
	}
	failure := eventPayload[types.AnswerErrorEvent](t, frames[7])
	if failure.Message == "" || strings.Contains(failure.Message, "provider failed") {
		t.Errorf("error event = %+v, want the generic message without the cause", failure)
	}
}
