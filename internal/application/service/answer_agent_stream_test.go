package service

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"

	"github.com/phongnd2802/trelis/internal/logger"
	"github.com/phongnd2802/trelis/internal/types"
	"github.com/phongnd2802/trelis/internal/types/interfaces"
)

// endlessAgentTurn emits events until its context is cancelled, with a safety
// cap so the test fails on its assertion instead of hanging.
type endlessAgentTurn struct {
	emitted   int
	cancelled bool
}

func (t *endlessAgentTurn) Run(ctx context.Context, _ interfaces.ToolApprovalGate,
	observe func(types.AgentEvent),
) (*types.AgentResult, error) {
	for range 100 {
		if ctx.Err() != nil {
			t.cancelled = true
			return nil, ctx.Err()
		}
		t.emitted++
		observe(types.AgentEvent{Type: types.AnswerEventToolCall, Data: types.AnswerToolCallEvent{
			Step: 1, CallID: "call_1", Tool: "loop",
		}})
	}
	return nil, errors.New("the turn kept emitting events after its stream ended")
}

func TestAnAgentTurnStopsWhenItsStreamEnds(t *testing.T) {
	core, logs := observer.New(zapcore.DebugLevel)
	ctx := logger.WithContext(context.Background(), zap.New(core))
	svc := &answerService{streams: newAnswerStreamHub(time.Minute, 3)}
	owner := uuid.New()
	answerID := svc.streams.start(owner)
	turn := &endlessAgentTurn{}

	if err := svc.generateAgent(ctx, answerID, owner, turn, nil, &types.AnswerRequest{}); err == nil {
		t.Error("generateAgent = nil, want the failure that ended the stream")
	}

	if !turn.cancelled {
		t.Fatalf("the turn emitted %d events and was never cancelled", turn.emitted)
	}
	if turn.emitted != 2 {
		t.Errorf("the turn emitted %d events, want 2 before the cap ended the stream", turn.emitted)
	}
	subscription, err := svc.streams.subscribe(answerID, owner, 0)
	if err != nil {
		t.Fatalf("subscribe: %v", err)
	}
	var terminals int
	for _, event := range subscription.Events {
		if event.Type == types.AnswerEventDone || event.Type == types.AnswerEventError {
			terminals++
		}
	}
	if terminals != 1 {
		t.Errorf("terminal events = %d, want the cap's one error event: %+v", terminals, subscription.Events)
	}
	last := subscription.Events[len(subscription.Events)-1]
	if last.Type != types.AnswerEventError {
		t.Fatalf("last event = %q, want the cap's error event", last.Type)
	}
	if payload, ok := last.Data.(types.AnswerErrorEvent); !ok || payload.Message != answerStreamCapMessage {
		t.Errorf("terminal error = %+v, want the cap's message", last.Data)
	}
	if entries := logs.FilterMessage("answer stream generation failed").All(); len(entries) != 0 {
		t.Errorf("logged %d generation failures, want none after the stream ended: %v", len(entries), entries)
	}
}

// recordingGateFactory records the gate it builds for one streamed answer.
type recordingGateFactory struct {
	gate            interfaces.ToolApprovalGate
	gotPrincipal    uuid.UUID
	gotAnswer       uuid.UUID
	gotConversation *uuid.UUID
}

func (f *recordingGateFactory) Gate(principalID, answerID uuid.UUID,
	conversationID *uuid.UUID,
) interfaces.ToolApprovalGate {
	f.gotPrincipal, f.gotAnswer, f.gotConversation = principalID, answerID, conversationID
	return f.gate
}

// allowedGate is a gate whose calls are already allowed for the Conversation.
type allowedGate struct{}

func (allowedGate) Request(context.Context, types.ToolApprovalRequest) (*types.ToolApproval, error) {
	return nil, nil
}

func (allowedGate) Wait(context.Context, uuid.UUID) (types.ToolApprovalStatus, error) {
	return types.ToolApprovalApproved, nil
}

func TestAStreamedAgentAnswerWaitsOnAGateForItsPrincipalAndAnswer(t *testing.T) {
	principalID := uuid.New()
	engine := &scriptedAgentEngine{result: &types.AgentResult{Answer: "Answer.", FinishReason: "stop"}}
	factory := &recordingGateFactory{gate: allowedGate{}}
	svc := NewAnswerService(&forbiddenAnswerRetrieval{t}, nil, nil, nil,
		WithAgentEngine(engine), WithToolApprovals(factory))
	ctx := callerContext(principalID)

	answerID, err := svc.StartAnswerStream(ctx, agentAnswerRequest("question", false))
	if err != nil {
		t.Fatalf("StartAnswerStream: %v", err)
	}
	events := collectAnswerEvents(t, ctx, svc, answerID)
	if last := events[len(events)-1]; last.Type != types.AnswerEventDone {
		t.Fatalf("last event = %q, want done", last.Type)
	}
	if factory.gotPrincipal != principalID || factory.gotAnswer != answerID ||
		factory.gotConversation != nil {
		t.Errorf("gate built for principal %s, answer %s, conversation %v; want %s, %s and none",
			factory.gotPrincipal, factory.gotAnswer, factory.gotConversation, principalID, answerID)
	}
	if !engine.gotOfferApproval {
		t.Error("a streamed agent answer did not offer approval-required tools")
	}
	if engine.gotRunGate != factory.gate {
		t.Error("the turn did not run with the gate built for its answer")
	}
}

func TestAStreamedAgentTurnRecordsTheToolAndHistorySourceDocuments(t *testing.T) {
	conversationID, principalID := uuid.New(), uuid.New()
	results := answerResults()
	toolDocument, historyDocument := results[0].DocumentID, uuid.New()
	history := []types.ConversationTurn{{
		Seq: 1, ConversationID: conversationID, Question: "earlier question", Answer: "earlier answer",
		SourceDocumentIDs: []uuid.UUID{historyDocument},
	}}
	conversations := &fakeConversations{owned: true, turns: history}
	compactor := &fakeHistoryCompactor{compacted: &types.CompactedHistory{Turns: history}}
	engine := &scriptedAgentEngine{result: &types.AgentResult{
		Answer:       "Alpha [1].",
		Sources:      results[:1],
		FinishReason: "stop",
	}}
	svc := NewAnswerService(&forbiddenAnswerRetrieval{t}, nil, conversations,
		&fakeReadableDocuments{readable: []uuid.UUID{toolDocument, historyDocument}},
		WithAgentEngine(engine), WithHistoryCompactor(compactor))
	ctx := callerContext(principalID)

	answerID, err := svc.StartAnswerStream(ctx,
		agentConversationAnswerRequest("follow-up question", conversationID, false))
	if err != nil {
		t.Fatalf("StartAnswerStream: %v", err)
	}
	events := collectAnswerEvents(t, ctx, svc, answerID)

	last := events[len(events)-1]
	if last.Type != types.AnswerEventDone {
		t.Fatalf("last event = %q, want done", last.Type)
	}
	if conversations.inserts != 1 {
		t.Fatalf("recorded %d turns, want exactly one", conversations.inserts)
	}
	turn := conversations.inserted[0]
	if turn.Question != "follow-up question" || turn.Answer != "Alpha [1]." || turn.RewrittenQuery != nil {
		t.Errorf("recorded turn = %+v, want the raw question, cleaned answer and no rewritten query", turn)
	}
	if want := []uuid.UUID{toolDocument, historyDocument}; !slices.Equal(turn.SourceDocumentIDs, want) {
		t.Errorf("turn source Documents = %v, want the tool and history sources %v",
			turn.SourceDocumentIDs, want)
	}
	if conversations.insertedAs[0] != principalID {
		t.Errorf("turn recorded as %s, want the caller %s", conversations.insertedAs[0], principalID)
	}
}

func TestAStreamedAgentRecordFailureEndsWithTheErrorEvent(t *testing.T) {
	cause := errors.New("postgres down")
	conversations := &fakeConversations{owned: true, insertErr: cause}
	engine := &scriptedAgentEngine{result: &types.AgentResult{
		Answer:       "Alpha [1].",
		Sources:      answerResults()[:1],
		FinishReason: "stop",
	}}
	svc := NewAnswerService(&forbiddenAnswerRetrieval{t}, nil, conversations, &fakeReadableDocuments{},
		WithAgentEngine(engine), WithHistoryCompactor(&fakeHistoryCompactor{}))
	ctx := callerContext(uuid.New())

	answerID, err := svc.StartAnswerStream(ctx,
		agentConversationAnswerRequest("who won?", uuid.New(), false))
	if err != nil {
		t.Fatalf("StartAnswerStream: %v", err)
	}
	events := collectAnswerEvents(t, ctx, svc, answerID)

	last := events[len(events)-1]
	failure, ok := last.Data.(types.AnswerErrorEvent)
	if !ok || last.Type != types.AnswerEventError {
		t.Fatalf("last event = %+v, want the error event when the turn cannot be recorded", last)
	}
	if failure.Message != answerStreamErrorMessage || strings.Contains(failure.Message, "postgres") {
		t.Errorf("error message = %q, want the generic client message", failure.Message)
	}
	for _, event := range events {
		if event.Type == types.AnswerEventDone {
			t.Error("a failed record also emitted done, want only the error")
		}
	}
	if conversations.inserts != 1 {
		t.Errorf("record attempts = %d, want the one that failed", conversations.inserts)
	}
}
