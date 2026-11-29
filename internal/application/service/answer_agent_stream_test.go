package service

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"

	"github.com/phongnd2802/trelis/internal/logger"
	"github.com/phongnd2802/trelis/internal/types"
)

// endlessAgentTurn emits events until its context is cancelled, with a safety
// cap so the test fails on its assertion instead of hanging.
type endlessAgentTurn struct {
	emitted   int
	cancelled bool
}

func (t *endlessAgentTurn) Run(ctx context.Context, observe func(types.AgentEvent)) (*types.AgentResult, error) {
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

	svc.generateAgent(ctx, answerID, turn, &types.AnswerRequest{})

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
