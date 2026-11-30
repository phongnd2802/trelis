package service

import (
	"testing"

	"github.com/google/uuid"

	"github.com/phongnd2802/trelis/internal/tracing/spantest"
	"github.com/phongnd2802/trelis/internal/types"
)

func TestAPipelineAnswerIsOneSpan(t *testing.T) {
	recorder := spantest.Capture(t)
	svc := NewAnswerService(
		&stubAnswerRetrieval{result: &types.RetrievalResult{Results: answerResults()}},
		&fakeGenerator{reply: &types.ChatResponse{Content: "Answer [1]."}},
		nil, &fakeReadableDocuments{})

	if _, err := svc.Answer(callerContext(uuid.New()), answerRequest("question-content-marker", false)); err != nil {
		t.Fatalf("Answer: %v", err)
	}

	spans := recorder.Ended()
	span, ok := spantest.Find(spans, "answer")
	if !ok {
		t.Fatalf("no span named answer among %d spans", len(spans))
	}
	if value, ok := spantest.Attribute(span, "trelis.answer.mode"); !ok || value.AsString() != "pipeline" {
		t.Errorf("answer mode = %q (present %v), want pipeline", value.AsString(), ok)
	}
	if _, ok := spantest.Attribute(span, "langfuse.session.id"); ok {
		t.Error("an answer without a Conversation carries a session ID")
	}
	spantest.AssertNoContent(t, spans, "question-content-marker", "Answer [1].")
}

func TestAnAnswerSpanUsesTheConversationAsItsSession(t *testing.T) {
	recorder := spantest.Capture(t)
	conversationID := uuid.New()
	conversations := &fakeConversations{owned: true}
	svc := NewAnswerService(
		&stubAnswerRetrieval{result: &types.RetrievalResult{Results: answerResults()}},
		&fakeGenerator{reply: &types.ChatResponse{Content: "Answer [1]."}},
		conversations, &fakeReadableDocuments{})

	if _, err := svc.Answer(callerContext(uuid.New()),
		conversationAnswerRequest("question-content-marker", conversationID, false)); err != nil {
		t.Fatalf("Answer: %v", err)
	}

	spans := recorder.Ended()
	span, ok := spantest.Find(spans, "answer")
	if !ok {
		t.Fatalf("no span named answer among %d spans", len(spans))
	}
	if value, ok := spantest.Attribute(span, "langfuse.session.id"); !ok || value.AsString() != conversationID.String() {
		t.Errorf("session ID = %q (present %v), want %s", value.AsString(), ok, conversationID)
	}
	spantest.AssertNoContent(t, spans, "question-content-marker", "Answer [1].")
}
