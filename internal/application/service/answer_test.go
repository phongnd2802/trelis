package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/phongnd2802/trelis/internal/application/repository"
	apperrors "github.com/phongnd2802/trelis/internal/errors"
	"github.com/phongnd2802/trelis/internal/types"
	"github.com/phongnd2802/trelis/internal/types/interfaces"
)

// fakeConversations stands in for the Conversation repository: one owned
// Conversation, fixed recent turns and a record of every call.
type fakeConversations struct {
	interfaces.ConversationRepository
	owned      bool
	getErr     error
	listErr    error
	insertErr  error
	turns      []types.ConversationTurn
	getCalls   int
	listCalls  int
	inserts    int
	gotOwner   uuid.UUID
	gotID      uuid.UUID
	gotLimit   int
	inserted   []*types.ConversationTurn
	insertedAs []uuid.UUID
	createdAs  uuid.UUID
	created    *types.Conversation
}

func (f *fakeConversations) CreateConversation(_ context.Context, principalID uuid.UUID) (*types.Conversation, error) {
	f.createdAs = principalID
	return f.created, f.getErr
}

func (f *fakeConversations) ListConversationTurns(_ context.Context,
	_ uuid.UUID,
) ([]types.ConversationTurn, error) {
	f.listCalls++
	return f.turns, f.listErr
}

func (f *fakeConversations) GetConversation(_ context.Context, principalID, id uuid.UUID) (*types.Conversation, error) {
	f.getCalls++
	f.gotOwner, f.gotID = principalID, id
	if f.getErr != nil {
		return nil, f.getErr
	}
	if !f.owned {
		return nil, repository.ErrConversationNotFound
	}
	return &types.Conversation{ID: id, CreatedAt: time.Now()}, nil
}

func (f *fakeConversations) ListRecentConversationTurns(_ context.Context, _ uuid.UUID,
	limit int,
) ([]types.ConversationTurn, error) {
	f.listCalls++
	f.gotLimit = limit
	return f.turns, f.listErr
}

func (f *fakeConversations) InsertConversationTurn(_ context.Context, principalID uuid.UUID,
	turn *types.ConversationTurn,
) (*types.ConversationTurn, error) {
	f.inserts++
	f.inserted = append(f.inserted, turn)
	f.insertedAs = append(f.insertedAs, principalID)
	if f.insertErr != nil {
		return nil, f.insertErr
	}
	stored := *turn
	stored.Seq = int64(f.inserts)
	stored.CreatedAt = time.Now()
	return &stored, nil
}

// stubAnswerRetrieval records the retrieval request and answers a fixed
// result, so the answer tests can check what the service asked retrieval for
// without a database or an embedding model.
type stubAnswerRetrieval struct {
	result   *types.RetrievalResult
	err      error
	checkErr error
	calls    int
	got      *types.RetrievalRequest
	// progress, when set, is reported through ctx before the result, as the
	// steps it stands in for would report it.
	progress []types.AnswerProgressEvent
}

func (s *stubAnswerRetrieval) CheckConfig(*types.RetrievalRequest) error { return s.checkErr }

func (s *stubAnswerRetrieval) Retrieve(ctx context.Context, req *types.RetrievalRequest) (*types.RetrievalResult, error) {
	s.calls++
	s.got = req
	for _, event := range s.progress {
		types.ReportProgress(ctx, event)
	}
	// The real service always answers the query it ran with; the stub stands
	// in for it, so a result that left Query out ran with the request's.
	if s.result != nil && s.result.Query == "" {
		s.result.Query = req.Query
	}
	return s.result, s.err
}

// forbiddenAnswerRetrieval fails the test when the answer service retrieves.
type forbiddenAnswerRetrieval struct{ t *testing.T }

func (f *forbiddenAnswerRetrieval) CheckConfig(*types.RetrievalRequest) error { return nil }

func (f *forbiddenAnswerRetrieval) Retrieve(context.Context, *types.RetrievalRequest) (*types.RetrievalResult, error) {
	f.t.Error("retrieval called when the answer must not retrieve")
	return nil, nil
}

// fakeGenerator records the turns it was sent and answers a fixed reply,
// streamed when the answer service asks for chunks.
type fakeGenerator struct {
	reply *types.ChatResponse
	// replies, when set, answers one call each in order before reply is used,
	// so a test can script a rewrite then a decomposition.
	replies  []*types.ChatResponse
	err      error
	model    string
	calls    int
	gotTurns []types.ChatTurn
	// allTurns records every call's turns, not only the last.
	allTurns [][]types.ChatTurn

	streamErr   error
	stream      func(context.Context) (<-chan types.StreamResponse, error)
	chunks      []types.StreamResponse
	streamCalls int
}

func (f *fakeGenerator) Generate(_ context.Context, turns []types.ChatTurn) (*types.ChatResponse, error) {
	f.calls++
	f.gotTurns = append([]types.ChatTurn(nil), turns...)
	f.allTurns = append(f.allTurns, append([]types.ChatTurn(nil), turns...))
	if len(f.replies) > 0 {
		reply := f.replies[0]
		f.replies = f.replies[1:]
		return reply, f.err
	}
	return f.reply, f.err
}

func (f *fakeGenerator) GenerateStream(ctx context.Context, turns []types.ChatTurn) (<-chan types.StreamResponse, error) {
	f.streamCalls++
	f.gotTurns = append([]types.ChatTurn(nil), turns...)
	if f.streamErr != nil {
		return nil, f.streamErr
	}
	if f.stream != nil {
		return f.stream(ctx)
	}
	ch := make(chan types.StreamResponse, len(f.chunks))
	for _, chunk := range f.chunks {
		ch <- chunk
	}
	close(ch)
	return ch, nil
}

func (f *fakeGenerator) GetModelName() string { return f.model }

// forbiddenAnswerGenerator fails the test when the answer service calls the
// chat role.
type forbiddenAnswerGenerator struct{ t *testing.T }

func (f *forbiddenAnswerGenerator) Generate(context.Context, []types.ChatTurn) (*types.ChatResponse, error) {
	f.t.Error("chat role called when the answer must not call it")
	return nil, nil
}

func (f *forbiddenAnswerGenerator) GenerateStream(context.Context, []types.ChatTurn) (<-chan types.StreamResponse, error) {
	f.t.Error("chat role streamed when the answer must not call it")
	return nil, nil
}

func (f *forbiddenAnswerGenerator) GetModelName() string { return "forbidden" }

// fakeHistoryCompactor records the history it was asked to compact and answers
// a fixed CompactedHistory, so the answer tests can check what the agent path
// prepared without a chat call.
type fakeHistoryCompactor struct {
	compacted *types.CompactedHistory
	err       error
	calls     int
	got       []types.ConversationTurn
	// progress, when set, is reported through ctx as the real compactor
	// reports the compact_history step.
	progress []types.AnswerProgressEvent
}

func (f *fakeHistoryCompactor) CompactHistory(ctx context.Context,
	history []types.ConversationTurn,
) (*types.CompactedHistory, error) {
	f.calls++
	f.got = slices.Clone(history)
	for _, event := range f.progress {
		types.ReportProgress(ctx, event)
	}
	return f.compacted, f.err
}

// scriptedAgentEngine records what Begin was asked to start and answers a
// fixed result, so the service tests can exercise the agent path without a
// model.
type scriptedAgentEngine struct {
	result           *types.AgentResult
	beginErr         error
	runErr           error
	calls            int
	gotReq           *types.AnswerRequest
	gotHistory       *types.CompactedHistory
	gotOfferApproval bool
	gotRunGate       interfaces.ToolApprovalGate
}

func (e *scriptedAgentEngine) Begin(_ context.Context, req *types.AnswerRequest,
	history *types.CompactedHistory, offerApprovalRequired bool,
) (interfaces.AgentTurn, error) {
	e.calls++
	e.gotReq, e.gotHistory = req, history
	e.gotOfferApproval = offerApprovalRequired
	if e.beginErr != nil {
		return nil, e.beginErr
	}
	return &scriptedAgentTurn{engine: e, result: e.result, err: e.runErr}, nil
}

// scriptedAgentTurn answers one fixed AgentResult.
type scriptedAgentTurn struct {
	engine *scriptedAgentEngine
	result *types.AgentResult
	err    error
}

func (t *scriptedAgentTurn) Run(_ context.Context, gate interfaces.ToolApprovalGate,
	_ func(types.AgentEvent),
) (*types.AgentResult, error) {
	if t.engine != nil {
		t.engine.gotRunGate = gate
	}
	return t.result, t.err
}

// answerResults are three retrieved Chunks with distinct text, headers and
// IDs.
func answerResults() []types.RetrievedChunk {
	return []types.RetrievedChunk{
		{
			ChunkID:       uuid.MustParse("0190d2a8-0000-7000-8000-000000000001"),
			DocumentID:    uuid.MustParse("0190d2a8-0000-7000-8000-0000000000b1"),
			Seq:           0,
			Content:       "Điều 1. Phạm vi điều chỉnh.",
			ContextHeader: "Chương I",
		},
		{
			ChunkID:    uuid.MustParse("0190d2a8-0000-7000-8000-000000000002"),
			DocumentID: uuid.MustParse("0190d2a8-0000-7000-8000-0000000000b2"),
			Seq:        1,
			Content:    "Điều 2. Đối tượng áp dụng.",
		},
		{
			ChunkID:       uuid.MustParse("0190d2a8-0000-7000-8000-000000000003"),
			DocumentID:    uuid.MustParse("0190d2a8-0000-7000-8000-0000000000b3"),
			Seq:           2,
			Content:       "Điều 3. Giải thích từ ngữ.",
			ContextHeader: "Chương II",
		},
	}
}

// answerRequest is a valid answer request with explicit values, so a test can
// assert they reach retrieval unchanged.
func answerRequest(query string, debug bool) *types.AnswerRequest {
	topK, rrfK, candidates := 3, 10, 7
	return &types.AnswerRequest{
		RetrievalRequest: types.RetrievalRequest{
			Query: query,
			TopK:  &topK,
			RetrievalConfig: &types.RetrievalConfig{
				Techniques:       []types.RetrievalTechnique{types.RetrievalTechniqueBM25, types.RetrievalTechniqueDense},
				RRFK:             &rrfK,
				RerankCandidates: &candidates,
			},
		},
		Debug: debug,
	}
}

// answerWith runs one answer against results and a generator reply.
func answerWith(t *testing.T, results []types.RetrievedChunk, reply *types.ChatResponse, debug bool) *types.AnswerResult {
	t.Helper()
	svc := NewAnswerService(&stubAnswerRetrieval{result: &types.RetrievalResult{Results: results}}, &fakeGenerator{reply: reply}, nil, &fakeReadableDocuments{})
	got, err := svc.Answer(callerContext(uuid.New()), answerRequest("who won?", debug))
	if err != nil {
		t.Fatalf("Answer: %v", err)
	}
	return got
}

func TestAnswerCitesEachRetrievedSourceOnceInFirstAppearanceOrder(t *testing.T) {
	results := answerResults()
	got := answerWith(t, results, &types.ChatResponse{
		Content:      "Alpha [1] and gamma [3]. Beta [1][3].",
		FinishReason: "stop",
	}, false)

	if want := "Alpha [1] and gamma [3]. Beta [1][3]."; got.Answer != want {
		t.Errorf("answer = %q, want %q with the valid markers kept", got.Answer, want)
	}
	want := []types.Citation{
		{Marker: 1, ChunkID: results[0].ChunkID, DocumentID: results[0].DocumentID},
		{Marker: 3, ChunkID: results[2].ChunkID, DocumentID: results[2].DocumentID},
	}
	if !reflect.DeepEqual(got.Citations, want) {
		t.Errorf("citations = %+v, want %+v", got.Citations, want)
	}
	if got.FinishReason != "stop" {
		t.Errorf("finish_reason = %q, want stop", got.FinishReason)
	}
}

func TestAnswerParsesCommaSeparatedMarkers(t *testing.T) {
	got := answerWith(t, answerResults(), &types.ChatResponse{
		Content:      "Both [1, 3] and then [2,3].",
		FinishReason: "stop",
	}, false)

	wantMarkers := []int{1, 3, 2}
	gotMarkers := make([]int, len(got.Citations))
	for i, c := range got.Citations {
		gotMarkers[i] = c.Marker
	}
	if !reflect.DeepEqual(gotMarkers, wantMarkers) {
		t.Errorf("citation markers = %v, want %v in order of first appearance", gotMarkers, wantMarkers)
	}
	for _, want := range []string{"[1, 3]", "[2, 3]"} {
		if !strings.Contains(got.Answer, want) {
			t.Errorf("answer %q does not keep the marker %s", got.Answer, want)
		}
	}
}

func TestAnOutOfRangeMarkerIsDropped(t *testing.T) {
	got := answerWith(t, answerResults(), &types.ChatResponse{
		Content:      "Alpha [1], nowhere [9], mixed [1, 9].",
		FinishReason: "stop",
	}, false)

	if want := "Alpha [1], nowhere, mixed [1]."; got.Answer != want {
		t.Errorf("answer = %q, want %q with the citations outside 1..3 and their leading space removed", got.Answer, want)
	}
	if len(got.Citations) != 1 || got.Citations[0].Marker != 1 {
		t.Errorf("citations = %+v, want only source 1", got.Citations)
	}
}

func TestAMarkerInsideCodeIsNotACitation(t *testing.T) {
	content := "Inline `arr[9]` here [1].\n\n```go\nvalues[3]\n```\n\nDone [2]."
	got := answerWith(t, answerResults(), &types.ChatResponse{Content: content, FinishReason: "stop"}, false)

	wantMarkers := []int{1, 2}
	gotMarkers := make([]int, len(got.Citations))
	for i, c := range got.Citations {
		gotMarkers[i] = c.Marker
	}
	if !reflect.DeepEqual(gotMarkers, wantMarkers) {
		t.Errorf("citation markers = %v, want only the markers outside code %v", gotMarkers, wantMarkers)
	}
	if got.Answer != content {
		t.Errorf("answer = %q, want the code left untouched and the valid markers kept", got.Answer)
	}
	for _, code := range []string{"`arr[9]`", "values[3]"} {
		if !strings.Contains(got.Answer, code) {
			t.Errorf("answer %q lost the code %s", got.Answer, code)
		}
	}
}

func TestAMarkdownLinkIsNotACitation(t *testing.T) {
	content := "See [2](https://example.com/thue) and [1]."
	got := answerWith(t, answerResults(), &types.ChatResponse{Content: content, FinishReason: "stop"}, false)

	if got.Answer != content {
		t.Errorf("answer = %q, want the Markdown link left untouched", got.Answer)
	}
	if len(got.Citations) != 1 || got.Citations[0].Marker != 1 {
		t.Errorf("citations = %+v, want only source 1 after the link", got.Citations)
	}
}

func TestTheNoSourceAnswerFollowsTheQuestionsLanguage(t *testing.T) {
	for name, tc := range map[string]struct {
		query string
		want  string
	}{
		"English question":              {"who won the election?", noSourcesAnswer},
		"Vietnamese question":           {"Thuế TNCN là gì?", noSourcesAnswerVietnamese},
		"Vietnamese without diacritics": {"thue tncn la gi?", noSourcesAnswer},
	} {
		t.Run(name, func(t *testing.T) {
			svc := NewAnswerService(
				&stubAnswerRetrieval{result: &types.RetrievalResult{Results: []types.RetrievedChunk{}}},
				&forbiddenAnswerGenerator{t}, nil, &fakeReadableDocuments{})

			got, err := svc.Answer(callerContext(uuid.New()), &types.AnswerRequest{
				RetrievalRequest: types.RetrievalRequest{Query: tc.query},
			})
			if err != nil {
				t.Fatalf("Answer: %v", err)
			}
			if got.Answer != tc.want {
				t.Errorf("answer = %q, want %q for the query %q", got.Answer, tc.want, tc.query)
			}
		})
	}
}

func TestTheChatRoleReceivesTheSourcesInRetrievalOrder(t *testing.T) {
	results := answerResults()
	gen := &fakeGenerator{reply: &types.ChatResponse{Content: "Answer [1].", FinishReason: "stop"}}
	retrieval := &stubAnswerRetrieval{result: &types.RetrievalResult{Results: results}}
	svc := NewAnswerService(retrieval, gen, nil, &fakeReadableDocuments{})

	if _, err := svc.Answer(callerContext(uuid.New()), answerRequest("who won?", false)); err != nil {
		t.Fatalf("Answer: %v", err)
	}
	if gen.calls != 1 {
		t.Fatalf("chat role called %d times, want once", gen.calls)
	}
	if len(gen.gotTurns) != 2 {
		t.Fatalf("turns = %+v, want a system and a user turn", gen.gotTurns)
	}
	if system := gen.gotTurns[0]; system.Role != types.ChatRoleSystem || system.Content == "" {
		t.Errorf("turn 0 = %+v, want a non-blank system prompt", system)
	}
	user := gen.gotTurns[1]
	if user.Role != types.ChatRoleUser {
		t.Errorf("turn 1 role = %q, want %q", user.Role, types.ChatRoleUser)
	}
	last := -1
	for i, result := range results {
		marker := fmt.Sprintf("[%d]", i+1)
		markerAt := strings.Index(user.Content, marker)
		text := chunkText(&types.Chunk{Content: result.Content, ContextHeader: result.ContextHeader})
		textAt := strings.Index(user.Content, text)
		if markerAt < 0 || textAt < 0 {
			t.Errorf("user message %q does not carry source %d (%s) and its text %q", user.Content, i+1, marker, text)
			continue
		}
		if markerAt <= last {
			t.Errorf("source %d appears out of retrieval order in %q", i+1, user.Content)
		}
		last = markerAt
	}
	if !strings.Contains(user.Content, "who won?") {
		t.Errorf("user message %q does not ask the question", user.Content)
	}
}

func TestNoRetrievedChunkAnswersWithoutCallingTheChatRole(t *testing.T) {
	retrieval := &stubAnswerRetrieval{result: &types.RetrievalResult{Results: []types.RetrievedChunk{}}}
	svc := NewAnswerService(retrieval, &forbiddenAnswerGenerator{t}, nil, &fakeReadableDocuments{})

	got, err := svc.Answer(callerContext(uuid.New()), answerRequest("who won?", true))
	if err != nil {
		t.Fatalf("Answer: %v", err)
	}
	if retrieval.calls != 1 {
		t.Errorf("retrieval called %d times, want once", retrieval.calls)
	}
	if got.Answer != noSourcesAnswer {
		t.Errorf("answer = %q, want the fixed no-source sentence %q", got.Answer, noSourcesAnswer)
	}
	if got.Citations == nil || len(got.Citations) != 0 {
		t.Errorf("citations = %+v, want an empty non-nil list", got.Citations)
	}
	if got.FinishReason != "" {
		t.Errorf("finish_reason = %q, want empty with no chat call", got.FinishReason)
	}
	if got.Debug == nil || len(got.Debug.Trace) != 0 || got.Debug.Usage != (types.TokenUsage{}) {
		t.Errorf("debug = %+v, want no steps and zero usage when no chat call was made", got.Debug)
	}
}

func TestDebugCarriesTheResultsTraceAndUsage(t *testing.T) {
	results := answerResults()
	trace := []types.TraceStep{
		{Step: types.TraceStepSearch, Technique: types.RetrievalTechniqueBM25, DurationMS: 4, Candidates: intPointer(len(results))},
	}
	usage := types.TokenUsage{PromptTokens: 11, CompletionTokens: 7, TotalTokens: 18}
	retrieval := &stubAnswerRetrieval{result: &types.RetrievalResult{Results: results, Trace: trace}}
	gen := &fakeGenerator{model: "test-chat", reply: &types.ChatResponse{Content: "Answer [1].", FinishReason: "stop", Usage: usage}}
	svc := NewAnswerService(retrieval, gen, nil, &fakeReadableDocuments{})

	got, err := svc.Answer(callerContext(uuid.New()), answerRequest("who won?", true))
	if err != nil {
		t.Fatalf("Answer: %v", err)
	}
	if got.Debug == nil {
		t.Fatal("debug = nil, want the retrieved Chunks, trace and usage")
	}
	if !reflect.DeepEqual(got.Debug.Results, results) {
		t.Errorf("debug results = %+v, want the retrieved Chunks %+v", got.Debug.Results, results)
	}
	if got.Debug.Usage != usage {
		t.Errorf("debug usage = %+v, want %+v from the chat response", got.Debug.Usage, usage)
	}
	if len(got.Debug.Trace) != len(trace)+1 {
		t.Fatalf("debug trace = %+v, want the retrieval trace plus the generate step", got.Debug.Trace)
	}
	if !reflect.DeepEqual(got.Debug.Trace[:len(trace)], trace) {
		t.Errorf("debug trace starts with %+v, want the retrieval trace %+v", got.Debug.Trace, trace)
	}
	step := got.Debug.Trace[len(trace)]
	if step.Step != types.TraceStepGenerate || step.Model != gen.model || step.DurationMS < 0 || step.Technique != "" {
		t.Errorf("generate step = %+v, want the generate step naming %q with a duration and no technique", step, gen.model)
	}

	// Without debug the response carries no debug object at all.
	plain, err := svc.Answer(callerContext(uuid.New()), answerRequest("who won?", false))
	if err != nil {
		t.Fatalf("Answer without debug: %v", err)
	}
	if plain.Debug != nil {
		t.Errorf("debug = %+v, want nil when the request did not ask for it", plain.Debug)
	}
}

func TestDebugTraceCarriesTheResponseModel(t *testing.T) {
	const snapshot = "test-chat-2026-01-01"
	results := answerResults()
	trace := []types.TraceStep{
		{Step: types.TraceStepRewriteQuery, Technique: types.RetrievalTechniqueQueryRewrite, Model: "test-chat", ResponseModel: snapshot},
	}
	retrieval := &stubAnswerRetrieval{result: &types.RetrievalResult{Results: results, Trace: trace}}
	gen := &fakeGenerator{model: "test-chat", reply: &types.ChatResponse{
		Content: "Answer [1].", ResponseModel: snapshot,
	}}
	svc := NewAnswerService(retrieval, gen, nil, &fakeReadableDocuments{})

	got, err := svc.Answer(callerContext(uuid.New()), answerRequest("who won?", true))
	if err != nil {
		t.Fatalf("Answer: %v", err)
	}
	if got.Debug == nil {
		t.Fatal("debug = nil, want the trace")
	}
	generate := got.Debug.Trace[len(got.Debug.Trace)-1]
	if generate.Step != types.TraceStepGenerate || generate.ResponseModel != snapshot {
		t.Errorf("generate step = %+v, want response_model %s", generate, snapshot)
	}
	raw, err := json.Marshal(got.Debug.Trace)
	if err != nil {
		t.Fatalf("marshal trace: %v", err)
	}
	if !strings.Contains(string(raw), `"response_model":"`+snapshot+`"`) {
		t.Errorf("trace JSON = %s, want the response model", raw)
	}
}

func TestDebugTraceOmitsAnAbsentResponseModel(t *testing.T) {
	retrieval := &stubAnswerRetrieval{result: &types.RetrievalResult{Results: answerResults()}}
	gen := &fakeGenerator{model: "test-chat", reply: &types.ChatResponse{Content: "Answer [1]."}}
	svc := NewAnswerService(retrieval, gen, nil, &fakeReadableDocuments{})

	got, err := svc.Answer(callerContext(uuid.New()), answerRequest("who won?", true))
	if err != nil {
		t.Fatalf("Answer: %v", err)
	}
	raw, err := json.Marshal(got.Debug.Trace)
	if err != nil {
		t.Fatalf("marshal trace: %v", err)
	}
	if strings.Contains(string(raw), "response_model") {
		t.Errorf("trace JSON = %s, want no response_model when the provider named none", raw)
	}
}

func TestAgentDebugTraceCarriesTheResponseModel(t *testing.T) {
	const snapshot = "test-chat-2026-01-01"
	result := &types.AgentResult{
		Answer: "Answer.", FinishReason: "stop",
		Trace: []types.TraceStep{{
			Step: types.TraceStepAgentStep, Model: "test-chat", ResponseModel: snapshot,
		}},
	}
	svc := NewAnswerService(&forbiddenAnswerRetrieval{t}, nil, nil, nil,
		WithAgentEngine(&scriptedAgentEngine{result: result}))

	got, err := svc.Answer(callerContext(uuid.New()), agentAnswerRequest("question", true))
	if err != nil {
		t.Fatalf("Answer: %v", err)
	}
	if got.Debug == nil || len(got.Debug.Trace) != 1 || got.Debug.Trace[0].ResponseModel != snapshot {
		t.Errorf("agent debug trace = %+v, want the agent_step's response_model %s", got.Debug, snapshot)
	}
}

func TestTheAnswerSendsTheRetrievalConfigUnchangedToTheRetrievalService(t *testing.T) {
	results := answerResults()
	retrieval := &stubAnswerRetrieval{result: &types.RetrievalResult{Results: results}}
	svc := NewAnswerService(retrieval, &fakeGenerator{reply: &types.ChatResponse{Content: "Answer [1]."}}, nil, &fakeReadableDocuments{})

	req := answerRequest("thue tncn", false)
	if _, err := svc.Answer(callerContext(uuid.New()), req); err != nil {
		t.Fatalf("Answer: %v", err)
	}
	got := retrieval.got
	if got == nil {
		t.Fatal("retrieval was not called")
	}
	if got.Query != "thue tncn" {
		t.Errorf("query = %q, want the question", got.Query)
	}
	if got.TopK == nil || *got.TopK != 3 {
		t.Errorf("top_k = %v, want 3", got.TopK)
	}
	if got.RetrievalConfig == nil || len(got.RetrievalConfig.Techniques) != 2 ||
		got.RetrievalConfig.Techniques[0] != types.RetrievalTechniqueBM25 ||
		got.RetrievalConfig.Techniques[1] != types.RetrievalTechniqueDense {
		t.Errorf("retrieval_config = %+v, want bm25 and dense", got.RetrievalConfig)
	}
	if got.RetrievalConfig.RRFK == nil || *got.RetrievalConfig.RRFK != 10 {
		t.Errorf("rrf_k = %v, want 10", got.RetrievalConfig.RRFK)
	}
	if got.RetrievalConfig.RerankCandidates == nil || *got.RetrievalConfig.RerankCandidates != 7 {
		t.Errorf("rerank_candidates = %v, want 7", got.RetrievalConfig.RerankCandidates)
	}
}

func TestAnAnswerWithoutAChatModelIs503BeforeRetrieval(t *testing.T) {
	svc := NewAnswerService(&forbiddenAnswerRetrieval{t}, nil, nil, &fakeReadableDocuments{})

	_, err := svc.Answer(callerContext(uuid.New()), answerRequest("who won?", false))
	appErr, ok := apperrors.IsAppError(err)
	if !ok || appErr.HTTPCode != 503 || !strings.Contains(appErr.Message, "models.chat") {
		t.Errorf("Answer = %v, want a 503 error naming models.chat", err)
	}
}

func TestAnInvalidAnswerRequestIsValidation(t *testing.T) {
	svc := NewAnswerService(&forbiddenAnswerRetrieval{t}, &forbiddenAnswerGenerator{t}, nil, &fakeReadableDocuments{})

	_, err := svc.Answer(callerContext(uuid.New()), &types.AnswerRequest{})
	appErr, ok := apperrors.IsAppError(err)
	if !ok || appErr.HTTPCode != 400 || appErr.Code != apperrors.ErrValidation || !strings.Contains(appErr.Message, "query") {
		t.Errorf("Answer = %v, want a validation error about the query", err)
	}
}

func TestRetrievalErrorsPassThroughUnchanged(t *testing.T) {
	want := apperrors.NewServiceUnavailableError("dense retrieval needs models.embedding to be configured")
	svc := NewAnswerService(&stubAnswerRetrieval{err: want}, &fakeGenerator{}, nil, &fakeReadableDocuments{})

	_, err := svc.Answer(callerContext(uuid.New()), answerRequest("who won?", false))
	if err != want {
		t.Errorf("Answer = %v, want the retrieval error passed through unchanged", err)
	}
}

func TestAChatFailureFailsTheAnswer(t *testing.T) {
	cause := errors.New("provider refused")
	svc := NewAnswerService(
		&stubAnswerRetrieval{result: &types.RetrievalResult{Results: answerResults()}},
		&fakeGenerator{err: cause}, nil, &fakeReadableDocuments{})

	got, err := svc.Answer(callerContext(uuid.New()), answerRequest("who won?", false))
	if !errors.Is(err, cause) {
		t.Errorf("Answer = %v, want an error wrapping %v", err, cause)
	}
	if got != nil {
		t.Errorf("result = %+v, want nil when the chat role fails", got)
	}
}

// TestTheAnswerNeedsACaller guards the assumption every route behind the
// authentication middleware relies on.
func TestTheAnswerNeedsACaller(t *testing.T) {
	svc := NewAnswerService(&forbiddenAnswerRetrieval{t}, &forbiddenAnswerGenerator{t}, nil, &fakeReadableDocuments{})

	if _, err := svc.Answer(context.Background(), answerRequest("who won?", false)); err == nil {
		t.Error("Answer without a Principal = nil, want an error")
	}
}

// The fakes satisfy the contracts they stand in for.
var (
	_ interfaces.RetrievalService       = (*stubAnswerRetrieval)(nil)
	_ interfaces.Generator              = (*fakeGenerator)(nil)
	_ interfaces.ConversationRepository = (*fakeConversations)(nil)
)

// conversationAnswerRequest is an answer request carrying conversationID.
func conversationAnswerRequest(query string, conversationID uuid.UUID, debug bool) *types.AnswerRequest {
	req := answerRequest(query, debug)
	req.ConversationID = &conversationID
	return req
}

func TestAForeignConversationIsNotFoundBeforeRetrieving(t *testing.T) {
	conversationID := uuid.New()
	conversations := &fakeConversations{owned: false}
	svc := NewAnswerService(&forbiddenAnswerRetrieval{t}, &fakeGenerator{}, conversations, &fakeReadableDocuments{})

	got, err := svc.Answer(callerContext(uuid.New()), conversationAnswerRequest("who won?", conversationID, false))
	if got != nil {
		t.Errorf("result = %+v, want nil for a foreign Conversation", got)
	}
	appErr, ok := apperrors.IsAppError(err)
	if !ok {
		t.Fatalf("Answer = %v, want an AppError", err)
	}
	if appErr.Code != apperrors.ErrNotFound || appErr.HTTPCode != 404 || appErr.Message != "Conversation not found" {
		t.Errorf("error = %+v, want the shared Conversation 404", appErr)
	}
	if conversations.getCalls != 1 || conversations.gotID != conversationID {
		t.Errorf("GetConversation calls/id = %d/%s, want one for %s", conversations.getCalls, conversations.gotID, conversationID)
	}
}

func TestTheAnswerLoadsTheConfiguredNumberOfTurnsAsHistory(t *testing.T) {
	conversationID := uuid.New()
	turns := make([]types.ConversationTurn, 3)
	for i := range turns {
		turns[i] = types.ConversationTurn{
			Seq:            int64(i + 1),
			ConversationID: conversationID,
			Question:       fmt.Sprintf("question %d", i+1),
			Answer:         fmt.Sprintf("answer %d", i+1),
		}
	}
	conversations := &fakeConversations{owned: true, turns: turns}
	retrieval := &stubAnswerRetrieval{result: &types.RetrievalResult{Results: answerResults()}}
	svc := NewAnswerService(retrieval, &fakeGenerator{reply: &types.ChatResponse{Content: "Answer [1]."}}, conversations, &fakeReadableDocuments{}, WithHistoryMaxTurns(3))

	if _, err := svc.Answer(callerContext(uuid.New()), conversationAnswerRequest("follow-up", conversationID, false)); err != nil {
		t.Fatalf("Answer: %v", err)
	}
	if conversations.listCalls != 1 || conversations.gotLimit != 3 {
		t.Errorf("ListRecentConversationTurns calls/limit = %d/%d, want one for 3",
			conversations.listCalls, conversations.gotLimit)
	}
	got := retrieval.got.History
	if len(got) != len(turns) {
		t.Fatalf("retrieval history = %+v, want the %d loaded turns", got, len(turns))
	}
	for i, turn := range got {
		if turn.Seq != turns[i].Seq || turn.Question != turns[i].Question || turn.Answer != turns[i].Answer {
			t.Errorf("history turn %d = %+v, want %+v", i, turn, turns[i])
		}
	}
}

func TestTheAnswerLoadsFiftyTurnsByDefault(t *testing.T) {
	conversations := &fakeConversations{owned: true}
	retrieval := &stubAnswerRetrieval{result: &types.RetrievalResult{Results: answerResults()}}
	svc := NewAnswerService(retrieval, &fakeGenerator{reply: &types.ChatResponse{Content: "Answer [1]."}}, conversations, &fakeReadableDocuments{})

	if _, err := svc.Answer(callerContext(uuid.New()), conversationAnswerRequest("follow-up", uuid.New(), false)); err != nil {
		t.Fatalf("Answer: %v", err)
	}
	if conversations.gotLimit != 50 {
		t.Errorf("ListRecentConversationTurns limit = %d, want the 50-turn default", conversations.gotLimit)
	}
}

func TestTheAnswerGeneratesWithTheRewrittenQuery(t *testing.T) {
	conversationID := uuid.New()
	conversations := &fakeConversations{owned: true, turns: []types.ConversationTurn{{
		Seq: 1, ConversationID: conversationID, Question: "Thuế TNCN là gì?", Answer: "Một loại thuế.",
	}}}
	retrieval := &stubAnswerRetrieval{result: &types.RetrievalResult{
		Results: answerResults(),
		Query:   "Thuế TNCN năm 2024",
	}}
	gen := &fakeGenerator{reply: &types.ChatResponse{Content: "Answer [1]."}}
	svc := NewAnswerService(retrieval, gen, conversations, &fakeReadableDocuments{})

	if _, err := svc.Answer(callerContext(uuid.New()),
		conversationAnswerRequest("và năm 2024 thì sao?", conversationID, false)); err != nil {
		t.Fatalf("Answer: %v", err)
	}
	user := gen.gotTurns[1].Content
	if !strings.Contains(user, "Question: Thuế TNCN năm 2024") {
		t.Errorf("generate prompt %q does not ask the rewritten query", user)
	}
	if strings.Contains(user, "Question: và năm 2024 thì sao?") {
		t.Errorf("generate prompt %q asks the raw follow-up", user)
	}
}

func TestTheTurnIsRecordedWithTheRawQuestionRewrittenQueryAndCleanedAnswer(t *testing.T) {
	conversationID := uuid.New()
	principalID := uuid.New()
	conversations := &fakeConversations{owned: true}
	rewritten := "Thuế TNCN năm 2024"
	retrieval := &stubAnswerRetrieval{result: &types.RetrievalResult{
		Results:        answerResults(),
		Query:          rewritten,
		RewrittenQuery: &rewritten,
		Trace: []types.TraceStep{{
			Step: types.TraceStepRewriteQuery, Technique: types.RetrievalTechniqueQueryRewrite,
			RewrittenQuery: rewritten,
		}},
	}}
	svc := NewAnswerService(retrieval, &fakeGenerator{reply: &types.ChatResponse{Content: "Alpha [1], nowhere [9]."}}, conversations, &fakeReadableDocuments{})

	if _, err := svc.Answer(callerContext(principalID),
		conversationAnswerRequest("và năm 2024 thì sao?", conversationID, false)); err != nil {
		t.Fatalf("Answer: %v", err)
	}
	if conversations.inserts != 1 {
		t.Fatalf("recorded %d turns, want exactly one", conversations.inserts)
	}
	turn := conversations.inserted[0]
	if turn.ConversationID != conversationID {
		t.Errorf("turn conversation = %s, want %s", turn.ConversationID, conversationID)
	}
	if turn.Question != "và năm 2024 thì sao?" {
		t.Errorf("turn question = %q, want the raw question", turn.Question)
	}
	if turn.RewrittenQuery == nil || *turn.RewrittenQuery != "Thuế TNCN năm 2024" {
		t.Errorf("turn rewritten query = %v, want the rewritten query", turn.RewrittenQuery)
	}
	if turn.Answer != "Alpha [1], nowhere." {
		t.Errorf("turn answer = %q, want the cleaned answer", turn.Answer)
	}
	if want := sourceDocumentIDs(answerResults()); !slices.Equal(turn.SourceDocumentIDs, want) {
		t.Errorf("turn source Documents = %v, want every retrieved Document %v", turn.SourceDocumentIDs, want)
	}
	if conversations.insertedAs[0] != principalID {
		t.Errorf("turn recorded as %s, want the caller %s", conversations.insertedAs[0], principalID)
	}
}

func TestATurnInheritsHistorySourcesOnlyWhenARewriteRan(t *testing.T) {
	resultDocuments := sourceDocumentIDs(answerResults())
	historyDocument := uuid.New()
	history := []types.ConversationTurn{{
		Seq: 1, Question: "earlier question", Answer: "earlier answer",
		SourceDocumentIDs: []uuid.UUID{historyDocument, resultDocuments[0]},
	}}
	for name, tc := range map[string]struct {
		rewrite bool
		want    []uuid.UUID
	}{
		"rewrite on":  {rewrite: true, want: append(slices.Clone(resultDocuments), historyDocument)},
		"rewrite off": {rewrite: false, want: resultDocuments},
	} {
		t.Run(name, func(t *testing.T) {
			conversations := &fakeConversations{owned: true, turns: history}
			retrieved := &types.RetrievalResult{Results: answerResults()}
			if tc.rewrite {
				rewritten := "rewritten query"
				retrieved.Query = rewritten
				retrieved.RewrittenQuery = &rewritten
			}
			documents := &fakeReadableDocuments{readable: []uuid.UUID{historyDocument, resultDocuments[0]}}
			svc := NewAnswerService(&stubAnswerRetrieval{result: retrieved},
				&fakeGenerator{reply: &types.ChatResponse{Content: "Answer [1]."}}, conversations, documents)

			if _, err := svc.Answer(callerContext(uuid.New()),
				conversationAnswerRequest("follow-up", uuid.New(), false)); err != nil {
				t.Fatalf("Answer: %v", err)
			}
			if conversations.inserts != 1 {
				t.Fatalf("recorded %d turns, want exactly one", conversations.inserts)
			}
			if got := conversations.inserted[0].SourceDocumentIDs; !slices.Equal(got, tc.want) {
				t.Errorf("turn source Documents = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestAnAnswerWithoutAConversationLoadsAndRecordsNothing(t *testing.T) {
	conversations := &fakeConversations{owned: true}
	svc := NewAnswerService(&stubAnswerRetrieval{result: &types.RetrievalResult{Results: answerResults()}}, &fakeGenerator{reply: &types.ChatResponse{Content: "Answer [1]."}}, conversations, &fakeReadableDocuments{})

	if _, err := svc.Answer(callerContext(uuid.New()), answerRequest("who won?", false)); err != nil {
		t.Fatalf("Answer: %v", err)
	}
	if conversations.getCalls+conversations.listCalls+conversations.inserts != 0 {
		t.Errorf("conversation repository called %d/%d/%d times without a conversation_id, want none",
			conversations.getCalls, conversations.listCalls, conversations.inserts)
	}
}

// agentAnswerRequest is a valid Agent Answer request.
func agentAnswerRequest(query string, debug bool) *types.AnswerRequest {
	req := answerRequest(query, debug)
	req.Mode = types.AnswerModeAgent
	return req
}

// agentConversationAnswerRequest is an Agent Answer request carrying
// conversationID.
func agentConversationAnswerRequest(query string, conversationID uuid.UUID,
	debug bool,
) *types.AnswerRequest {
	req := agentAnswerRequest(query, debug)
	req.ConversationID = &conversationID
	return req
}

func TestAnAgentAnswerLoadsAndCompactsTheConversationHistory(t *testing.T) {
	conversationID, principalID := uuid.New(), uuid.New()
	summaryUsage := types.TokenUsage{PromptTokens: 5, CompletionTokens: 2, TotalTokens: 7}
	chat := &fakeGenerator{
		model: "test-chat",
		reply: &types.ChatResponse{Content: "the summary", Usage: summaryUsage},
	}
	compactor := NewRetrievalService(&fakeReadableDocuments{}, &fakeChunkSearch{}, nil, nil, chat,
		WithHistoryBudget(1000))
	conversations := &fakeConversations{owned: true, turns: compactionHistory()}
	engine := &scriptedAgentEngine{result: &types.AgentResult{
		Answer:       "Answer [1].",
		Sources:      answerResults()[:1],
		FinishReason: "stop",
	}}
	svc := NewAnswerService(&forbiddenAnswerRetrieval{t}, nil, conversations, &fakeReadableDocuments{},
		WithAgentEngine(engine), WithHistoryCompactor(compactor))

	got, err := svc.Answer(callerContext(principalID),
		agentConversationAnswerRequest("follow-up", conversationID, false))
	if err != nil {
		t.Fatalf("Answer: %v", err)
	}
	if got.Answer != "Answer [1]." {
		t.Errorf("answer = %q, want the cited answer", got.Answer)
	}
	if engine.calls != 1 {
		t.Fatalf("agent began %d times, want once", engine.calls)
	}
	if engine.gotOfferApproval {
		t.Error("a JSON agent answer offered approval-required tools, want only the built-in ones")
	}
	if chat.calls != 1 {
		t.Errorf("chat called %d times, want the one compaction call", chat.calls)
	}
	history := engine.gotHistory
	if history == nil {
		t.Fatal("agent history = nil, want the prepared Conversation History")
	}
	if len(history.Turns) != 1 || history.Turns[0].Seq != 3 {
		t.Errorf("kept turns = %+v, want only the latest turn", history.Turns)
	}
	if history.Summary != "the summary" {
		t.Errorf("summary = %q, want the compaction call's reply", history.Summary)
	}
	if !history.Compacted() || history.Step.Step != types.TraceStepCompactHistory ||
		history.Step.Technique != "" ||
		history.Step.CompactedTurns == nil || *history.Step.CompactedTurns != 2 ||
		history.Step.Usage == nil || *history.Step.Usage != summaryUsage {
		t.Errorf("compaction step = %+v, want compact_history with no technique, two turns and its usage",
			history.Step)
	}
	if conversations.getCalls != 1 || conversations.listCalls != 1 {
		t.Errorf("conversation reads = %d gets, %d lists; want one ownership check and one history load",
			conversations.getCalls, conversations.listCalls)
	}
}

func TestAForeignConversationIsNotFoundBeforeAnyAgentCall(t *testing.T) {
	conversationID := uuid.New()
	conversations := &fakeConversations{owned: false}
	compactor := &fakeHistoryCompactor{}
	engine := &scriptedAgentEngine{result: &types.AgentResult{Answer: "Answer."}}
	svc := NewAnswerService(&forbiddenAnswerRetrieval{t}, nil, conversations, &fakeReadableDocuments{},
		WithAgentEngine(engine), WithHistoryCompactor(compactor))

	got, err := svc.Answer(callerContext(uuid.New()),
		agentConversationAnswerRequest("who won?", conversationID, false))
	if got != nil {
		t.Errorf("result = %+v, want nil for a foreign Conversation", got)
	}
	appErr, ok := apperrors.IsAppError(err)
	if !ok {
		t.Fatalf("Answer = %v, want an AppError", err)
	}
	if appErr.Code != apperrors.ErrNotFound || appErr.HTTPCode != 404 || appErr.Message != "Conversation not found" {
		t.Errorf("error = %+v, want the shared Conversation 404", appErr)
	}
	if engine.calls != 0 || compactor.calls != 0 {
		t.Errorf("agent began %d times and compaction ran %d times, want none before ownership",
			engine.calls, compactor.calls)
	}
}

func TestAForeignAgentConversationIsNotFoundWithoutTheChatRole(t *testing.T) {
	conversationID := uuid.New()
	conversations := &fakeConversations{owned: false}
	svc := NewAnswerService(&forbiddenAnswerRetrieval{t}, nil, conversations, &fakeReadableDocuments{})

	got, err := svc.Answer(callerContext(uuid.New()),
		agentConversationAnswerRequest("who won?", conversationID, false))
	if got != nil {
		t.Errorf("result = %+v, want nil for a foreign Conversation", got)
	}
	appErr, ok := apperrors.IsAppError(err)
	if !ok || appErr.Code != apperrors.ErrNotFound || appErr.HTTPCode != 404 {
		t.Fatalf("Answer = %v, want the Conversation 404 before the chat-role check", err)
	}
	if conversations.getCalls != 1 {
		t.Errorf("GetConversation calls = %d, want the ownership check", conversations.getCalls)
	}
}

func TestAnAgentConversationWithoutACompactorFailsWithTheWiringError(t *testing.T) {
	conversationID := uuid.New()
	conversations := &fakeConversations{owned: true, turns: []types.ConversationTurn{{
		Seq: 1, ConversationID: conversationID, Question: "earlier question", Answer: "earlier answer",
	}}}
	engine := &scriptedAgentEngine{result: &types.AgentResult{Answer: "Answer."}}
	svc := NewAnswerService(&forbiddenAnswerRetrieval{t}, nil, conversations, &fakeReadableDocuments{},
		WithAgentEngine(engine))

	got, err := svc.Answer(callerContext(uuid.New()),
		agentConversationAnswerRequest("follow-up", conversationID, false))
	if got != nil {
		t.Errorf("result = %+v, want nil", got)
	}
	if err == nil || !strings.Contains(err.Error(), "WithHistoryCompactor") {
		t.Fatalf("Answer = %v, want the missing compactor wiring error", err)
	}
	if _, ok := apperrors.IsAppError(err); ok {
		t.Errorf("error = %v, want a plain error mapped to 500", err)
	}
	if engine.calls != 0 {
		t.Errorf("agent began %d times, want none before the wiring check", engine.calls)
	}
}

func TestAnAgentAnswerSkipsWithheldHistoryTurns(t *testing.T) {
	conversationID, principalID := uuid.New(), uuid.New()
	readableDocument, restrictedDocument := uuid.New(), uuid.New()
	conversations := &fakeConversations{owned: true, turns: []types.ConversationTurn{
		{
			Seq: 1, ConversationID: conversationID, Question: "readable question",
			Answer: "readable answer", SourceDocumentIDs: []uuid.UUID{readableDocument},
		},
		{
			Seq: 2, ConversationID: conversationID, Question: "restricted question",
			Answer: "restricted answer", SourceDocumentIDs: []uuid.UUID{restrictedDocument},
		},
		{
			Seq: 3, ConversationID: conversationID, Question: "no-sources question",
			Answer: "fixed answer",
		},
	}}
	documents := &fakeReadableDocuments{readable: []uuid.UUID{readableDocument}}
	compactor := &fakeHistoryCompactor{compacted: &types.CompactedHistory{Turns: conversations.turns}}
	engine := &scriptedAgentEngine{result: &types.AgentResult{Answer: "Answer."}}
	svc := NewAnswerService(&forbiddenAnswerRetrieval{t}, nil, conversations, documents,
		WithAgentEngine(engine), WithHistoryCompactor(compactor))

	if _, err := svc.Answer(callerContext(principalID),
		agentConversationAnswerRequest("follow-up", conversationID, false)); err != nil {
		t.Fatalf("Answer: %v", err)
	}
	if documents.calls != 1 || documents.gotPrincipal != principalID {
		t.Errorf("readable Documents resolved %d times for %s, want once for the caller %s",
			documents.calls, documents.gotPrincipal, principalID)
	}
	if compactor.calls != 1 {
		t.Fatalf("compaction ran %d times, want the readable history prepared once", compactor.calls)
	}
	if len(compactor.got) != 2 || compactor.got[0].Question != "readable question" ||
		compactor.got[1].Question != "no-sources question" {
		t.Errorf("compacted history = %+v, want the readable and no-sources turns only", compactor.got)
	}
}

func TestAnAgentTurnRecordsTheToolAndHistorySourceDocuments(t *testing.T) {
	conversationID, principalID := uuid.New(), uuid.New()
	results := answerResults()
	toolDocument, secondDocument, historyDocument := results[0].DocumentID, results[1].DocumentID, uuid.New()
	history := []types.ConversationTurn{{
		Seq: 1, ConversationID: conversationID, Question: "earlier question", Answer: "earlier answer",
		SourceDocumentIDs: []uuid.UUID{historyDocument, toolDocument},
	}}
	conversations := &fakeConversations{owned: true, turns: history}
	compactor := &fakeHistoryCompactor{compacted: &types.CompactedHistory{Turns: history, Summary: "summary"}}
	engine := &scriptedAgentEngine{result: &types.AgentResult{
		Answer:       "Alpha [1], nowhere [9].",
		Sources:      []types.RetrievedChunk{results[0], results[1], results[0]},
		FinishReason: "stop",
	}}
	svc := NewAnswerService(&forbiddenAnswerRetrieval{t}, nil, conversations,
		&fakeReadableDocuments{readable: []uuid.UUID{toolDocument, historyDocument}},
		WithAgentEngine(engine), WithHistoryCompactor(compactor))

	got, err := svc.Answer(callerContext(principalID),
		agentConversationAnswerRequest("follow-up question", conversationID, false))
	if err != nil {
		t.Fatalf("Answer: %v", err)
	}
	if got.Answer != "Alpha [1], nowhere." {
		t.Errorf("answer = %q, want the cleaned answer", got.Answer)
	}
	if conversations.inserts != 1 {
		t.Fatalf("recorded %d turns, want exactly one", conversations.inserts)
	}
	turn := conversations.inserted[0]
	if turn.ConversationID != conversationID || turn.Question != "follow-up question" ||
		turn.RewrittenQuery != nil {
		t.Errorf("recorded turn = %+v, want the raw question and no rewritten query", turn)
	}
	if want := []uuid.UUID{toolDocument, secondDocument, historyDocument}; !slices.Equal(turn.SourceDocumentIDs, want) {
		t.Errorf("turn source Documents = %v, want tool sources then history sources %v",
			turn.SourceDocumentIDs, want)
	}
	if conversations.insertedAs[0] != principalID {
		t.Errorf("turn recorded as %s, want the caller %s", conversations.insertedAs[0], principalID)
	}
}

func TestAnAgentTurnRecordFailureFailsTheAnswer(t *testing.T) {
	cause := errors.New("postgres down")
	conversations := &fakeConversations{owned: true, insertErr: cause}
	engine := &scriptedAgentEngine{result: &types.AgentResult{Answer: "Answer."}}
	svc := NewAnswerService(&forbiddenAnswerRetrieval{t}, nil, conversations, &fakeReadableDocuments{},
		WithAgentEngine(engine), WithHistoryCompactor(&fakeHistoryCompactor{}))

	got, err := svc.Answer(callerContext(uuid.New()),
		agentConversationAnswerRequest("who won?", uuid.New(), false))
	if !errors.Is(err, cause) {
		t.Errorf("Answer = %v, want the record failure wrapped", err)
	}
	if got != nil {
		t.Errorf("result = %+v, want nil when the turn cannot be recorded", got)
	}
}

func TestDebugUsageSumsTheRetrievalChatAndGenerateCalls(t *testing.T) {
	conversationID := uuid.New()
	rewriteUsage := types.TokenUsage{PromptTokens: 10, CompletionTokens: 4, TotalTokens: 14}
	decomposeUsage := types.TokenUsage{PromptTokens: 5, CompletionTokens: 3, TotalTokens: 8}
	retrievalChatUsage := types.TokenUsage{PromptTokens: 15, CompletionTokens: 7, TotalTokens: 22}
	generateUsage := types.TokenUsage{PromptTokens: 11, CompletionTokens: 7, TotalTokens: 18}
	conversations := &fakeConversations{owned: true}
	rewritten := "standalone"
	retrieval := &stubAnswerRetrieval{result: &types.RetrievalResult{
		Results:        answerResults(),
		Query:          rewritten,
		RewrittenQuery: &rewritten,
		ChatUsage:      retrievalChatUsage,
		Trace: []types.TraceStep{
			{
				Step: types.TraceStepRewriteQuery, Technique: types.RetrievalTechniqueQueryRewrite,
				RewrittenQuery: rewritten, Usage: &rewriteUsage,
			},
			{
				Step: types.TraceStepDecomposeQuery, Technique: types.RetrievalTechniqueQueryDecomposition,
				Usage: &decomposeUsage,
			},
		},
	}}
	svc := NewAnswerService(retrieval, &fakeGenerator{reply: &types.ChatResponse{Content: "Answer [1].", Usage: generateUsage}}, conversations, &fakeReadableDocuments{})

	got, err := svc.Answer(callerContext(uuid.New()), conversationAnswerRequest("follow-up", conversationID, true))
	if err != nil {
		t.Fatalf("Answer: %v", err)
	}
	if got.Debug == nil {
		t.Fatal("debug = nil, want the summed usage")
	}
	want := types.TokenUsage{PromptTokens: 26, CompletionTokens: 14, TotalTokens: 40}
	if got.Debug.Usage != want {
		t.Errorf("debug usage = %+v, want retrieval's chat calls and generate summed to %+v", got.Debug.Usage, want)
	}

	// The no-source answer makes no generate call but still carries the
	// retrieval chat calls' usage.
	noSources := NewAnswerService(&stubAnswerRetrieval{result: &types.RetrievalResult{
		Results:        []types.RetrievedChunk{},
		RewrittenQuery: &rewritten,
		ChatUsage:      retrievalChatUsage,
		Trace: []types.TraceStep{
			{Step: types.TraceStepRewriteQuery, Technique: types.RetrievalTechniqueQueryRewrite, Usage: &rewriteUsage},
			{Step: types.TraceStepDecomposeQuery, Technique: types.RetrievalTechniqueQueryDecomposition, Usage: &decomposeUsage},
		},
	}}, &forbiddenAnswerGenerator{t}, conversations, &fakeReadableDocuments{})

	got, err = noSources.Answer(callerContext(uuid.New()), answerRequest("who won?", true))
	if err != nil {
		t.Fatalf("Answer without sources: %v", err)
	}
	if got.Debug == nil || got.Debug.Usage != retrievalChatUsage {
		t.Errorf("no-source debug = %+v, want retrieval's chat usage %+v", got.Debug, retrievalChatUsage)
	}
}

func TestDebugUsageIncludesTheHyDECHatCall(t *testing.T) {
	hydeUsage := types.TokenUsage{PromptTokens: 12, CompletionTokens: 6, TotalTokens: 18}
	generateUsage := types.TokenUsage{PromptTokens: 9, CompletionTokens: 5, TotalTokens: 14}
	docID := uuid.MustParse("0190d2a8-0000-7000-8000-0000000000b1")
	chunkID := uuid.MustParse("0190d2a8-0000-7000-8000-000000000001")
	const hypothetical = "Thuế TNCN là thuế thu nhập cá nhân."
	chunks := &fakeChunkSearch{denseMatches: []*types.ChunkMatch{
		chunkMatch(chunkID, docID, hypothetical, 0.9),
	}}
	retrieval := NewRetrievalService(&fakeReadableDocuments{readable: []uuid.UUID{docID}}, chunks,
		&fakeEmbedder{vectors: [][]float32{{1}}, model: "test-embedding"}, nil,
		&fakeGenerator{model: "test-chat", reply: &types.ChatResponse{Content: hypothetical, Usage: hydeUsage}})
	generate := &fakeGenerator{reply: &types.ChatResponse{
		Content: "Answer [1].", FinishReason: "stop", Usage: generateUsage,
	}}
	svc := NewAnswerService(retrieval, generate, nil, &fakeReadableDocuments{})

	req := answerRequest("Thuế TNCN là gì?", true)
	req.RetrievalConfig.Techniques = []types.RetrievalTechnique{
		types.RetrievalTechniqueDense, types.RetrievalTechniqueHyDE,
	}
	got, err := svc.Answer(callerContext(uuid.New()), req)
	if err != nil {
		t.Fatalf("Answer: %v", err)
	}
	if got.Debug == nil {
		t.Fatal("debug = nil, want the summed usage")
	}
	want := types.TokenUsage{PromptTokens: 21, CompletionTokens: 11, TotalTokens: 32}
	if got.Debug.Usage != want {
		t.Errorf("debug usage = %+v, want the hypothetical and generate calls summed to %+v",
			got.Debug.Usage, want)
	}
	sawHypothetical := false
	for _, step := range got.Debug.Trace {
		if step.Step != types.TraceStepGenerateHypothetical {
			continue
		}
		sawHypothetical = true
		if step.Hypothetical != hypothetical || step.Usage == nil || *step.Usage != hydeUsage {
			t.Errorf("generate_hypothetical step = %+v, want the text and usage the call made", step)
		}
	}
	if !sawHypothetical {
		t.Errorf("debug trace = %+v, want the generate_hypothetical step", got.Debug.Trace)
	}
}

func TestDebugUsageIncludesTheCompactionChatCall(t *testing.T) {
	summaryUsage := types.TokenUsage{PromptTokens: 5, CompletionTokens: 2, TotalTokens: 7}
	rewriteUsage := types.TokenUsage{PromptTokens: 4, CompletionTokens: 3, TotalTokens: 7}
	generateUsage := types.TokenUsage{PromptTokens: 6, CompletionTokens: 4, TotalTokens: 10}
	conversationID := uuid.New()
	docID := uuid.MustParse("0190d2a8-0000-7000-8000-0000000000b1")
	chunkID := uuid.MustParse("0190d2a8-0000-7000-8000-000000000001")
	chunks := &fakeChunkSearch{bm25Matches: []*types.ChunkMatch{
		{Chunk: &types.Chunk{ID: chunkID, DocumentID: docID, Seq: 0, Content: "Thuế TNCN năm 2024 giảm."}, Score: 2},
	}}
	chat := &fakeGenerator{
		model: "test-chat",
		replies: []*types.ChatResponse{
			{Content: "the summary", Usage: summaryUsage},
			{Content: "standalone", Usage: rewriteUsage},
		},
	}
	retrieval := NewRetrievalService(&fakeReadableDocuments{readable: []uuid.UUID{docID}}, chunks,
		nil, nil, chat, WithHistoryBudget(1000))
	conversations := &fakeConversations{owned: true, turns: compactionHistory()}
	generate := &fakeGenerator{reply: &types.ChatResponse{Content: "Answer [1].", Usage: generateUsage}}
	svc := NewAnswerService(retrieval, generate, conversations, &fakeReadableDocuments{})

	req := conversationAnswerRequest("và năm 2024 thì sao?", conversationID, true)
	req.RetrievalConfig.Techniques = []types.RetrievalTechnique{
		types.RetrievalTechniqueBM25, types.RetrievalTechniqueQueryRewrite,
	}
	got, err := svc.Answer(callerContext(uuid.New()), req)
	if err != nil {
		t.Fatalf("Answer: %v", err)
	}
	if got.Debug == nil {
		t.Fatal("debug = nil, want the summed usage")
	}
	want := types.TokenUsage{PromptTokens: 15, CompletionTokens: 9, TotalTokens: 24}
	if got.Debug.Usage != want {
		t.Errorf("debug usage = %+v, want the compaction, rewrite and generate calls summed to %+v",
			got.Debug.Usage, want)
	}
	if len(got.Debug.Trace) != 4 {
		t.Fatalf("debug trace = %+v, want compact_history, rewrite_query, search and generate", got.Debug.Trace)
	}
	compact := got.Debug.Trace[0]
	if compact.Step != types.TraceStepCompactHistory || compact.Summary != "the summary" ||
		compact.CompactedTurns == nil || *compact.CompactedTurns != 2 ||
		compact.Usage == nil || *compact.Usage != summaryUsage {
		t.Errorf("trace[0] = %+v, want the compact_history step with its summary, turn count and usage", compact)
	}
	if got.Debug.Trace[1].Step != types.TraceStepRewriteQuery ||
		got.Debug.Trace[1].RewrittenQuery != "standalone" {
		t.Errorf("trace[1] = %+v, want the rewrite_query step", got.Debug.Trace[1])
	}
	if got.Debug.Trace[3].Step != types.TraceStepGenerate {
		t.Errorf("trace[3] = %+v, want the generate step", got.Debug.Trace[3])
	}
}

func TestAFailedTurnRecordFailsTheAnswer(t *testing.T) {
	cause := errors.New("postgres down")
	conversations := &fakeConversations{owned: true, insertErr: cause}
	svc := NewAnswerService(&stubAnswerRetrieval{result: &types.RetrievalResult{Results: answerResults()}}, &fakeGenerator{reply: &types.ChatResponse{Content: "Answer [1]."}}, conversations, &fakeReadableDocuments{})

	got, err := svc.Answer(callerContext(uuid.New()),
		conversationAnswerRequest("who won?", uuid.New(), false))
	if !errors.Is(err, cause) {
		t.Errorf("Answer = %v, want the record failure wrapped", err)
	}
	if got != nil {
		t.Errorf("result = %+v, want nil when the turn cannot be recorded", got)
	}
}

func TestAWithheldTurnIsLeftOutOfTheHistory(t *testing.T) {
	conversationID, principalID := uuid.New(), uuid.New()
	readableDocument, restrictedDocument := uuid.New(), uuid.New()
	rewritten := "restricted vocabulary"
	conversations := &fakeConversations{owned: true, turns: []types.ConversationTurn{
		{
			Seq: 1, ConversationID: conversationID, Question: "readable question",
			Answer: "readable answer", SourceDocumentIDs: []uuid.UUID{readableDocument},
		},
		{
			Seq: 2, ConversationID: conversationID, Question: "restricted question",
			RewrittenQuery: &rewritten, Answer: "restricted answer",
			SourceDocumentIDs: []uuid.UUID{restrictedDocument},
		},
		{
			Seq: 3, ConversationID: conversationID, Question: "no-sources question",
			Answer: "fixed answer",
		},
	}}
	documents := &fakeReadableDocuments{readable: []uuid.UUID{readableDocument}}
	retrieval := &stubAnswerRetrieval{result: &types.RetrievalResult{Results: answerResults()}}
	svc := NewAnswerService(retrieval,
		&fakeGenerator{reply: &types.ChatResponse{Content: "Answer [1]."}}, conversations, documents)

	if _, err := svc.Answer(callerContext(principalID),
		conversationAnswerRequest("follow-up", conversationID, false)); err != nil {
		t.Fatalf("Answer: %v", err)
	}
	if documents.calls != 1 || documents.gotPrincipal != principalID {
		t.Errorf("readable Documents resolved %d times for %s, want once for the caller %s",
			documents.calls, documents.gotPrincipal, principalID)
	}
	got := retrieval.got.History
	if len(got) != 2 {
		t.Fatalf("history = %+v, want only the readable and no-sources turns", got)
	}
	if got[0].Question != "readable question" || got[1].Question != "no-sources question" {
		t.Errorf("history questions = %q, %q; want the readable and no-sources question", got[0].Question, got[1].Question)
	}
	for _, turn := range got {
		if turn.Question == "restricted question" {
			t.Errorf("history = %+v, want the withheld turn left out", got)
		}
	}
}

func TestSourceDocumentIDsAreDistinctInFirstAppearanceOrder(t *testing.T) {
	first, second := uuid.New(), uuid.New()
	results := []types.RetrievedChunk{
		{DocumentID: first},
		{DocumentID: second},
		{DocumentID: first},
	}
	got := sourceDocumentIDs(results)
	if want := []uuid.UUID{first, second}; !slices.Equal(got, want) {
		t.Errorf("sourceDocumentIDs = %v, want %v", got, want)
	}
	if empty := sourceDocumentIDs(nil); empty == nil || len(empty) != 0 {
		t.Errorf("sourceDocumentIDs(nil) = %#v, want an empty non-nil list", empty)
	}
}
