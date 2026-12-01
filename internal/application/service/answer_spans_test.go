package service

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/google/uuid"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"

	"github.com/phongnd2802/trelis/internal/config"
	"github.com/phongnd2802/trelis/internal/models/api"
	"github.com/phongnd2802/trelis/internal/models/chat"
	"github.com/phongnd2802/trelis/internal/models/modeltest"
	"github.com/phongnd2802/trelis/internal/tracing"
	"github.com/phongnd2802/trelis/internal/tracing/spantest"
	"github.com/phongnd2802/trelis/internal/types"
)

// withoutContent runs a test with tracing.capture_content off, so it checks
// the spans that must stay clean however capture is configured.
func withoutContent(t *testing.T) {
	t.Helper()
	t.Cleanup(tracing.ConfigureContent(false, 262144))
}

func TestAPipelineAnswerIsOneSpan(t *testing.T) {
	withoutContent(t)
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
	withoutContent(t)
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

// attributeJSON unmarshals one JSON span attribute into target.
func attributeJSON(t *testing.T, span sdktrace.ReadOnlySpan, key string, target any) {
	t.Helper()
	value, ok := spantest.Attribute(span, key)
	if !ok {
		t.Fatalf("span has no %s", key)
	}
	if err := json.Unmarshal([]byte(value.AsString()), target); err != nil {
		t.Fatalf("%s is not JSON: %v (%s)", key, err, value.AsString())
	}
}

func TestAPipelineAnswerSpanRecordsTheQuestionAndAnswer(t *testing.T) {
	recorder := spantest.Capture(t)
	svc := NewAnswerService(
		&stubAnswerRetrieval{result: &types.RetrievalResult{Results: answerResults()}},
		&fakeGenerator{reply: &types.ChatResponse{Content: "Answer [1]."}},
		nil, &fakeReadableDocuments{})

	if _, err := svc.Answer(callerContext(uuid.New()), answerRequest("question-content-marker", false)); err != nil {
		t.Fatalf("Answer: %v", err)
	}

	span, ok := spantest.Find(recorder.Ended(), "answer")
	if !ok {
		t.Fatal("no span named answer")
	}
	if value, ok := spantest.Attribute(span, "langfuse.trace.input"); !ok || value.AsString() != "question-content-marker" {
		t.Errorf("trace input = %q (present %v), want the question", value.AsString(), ok)
	}
	if value, ok := spantest.Attribute(span, "langfuse.trace.output"); !ok || value.AsString() != "Answer [1]." {
		t.Errorf("trace output = %q (present %v), want the cleaned answer", value.AsString(), ok)
	}
}

func TestAPipelineAnswerGenerationRecordsTheMessagesAndCompletion(t *testing.T) {
	recorder := spantest.Capture(t)
	provider := modeltest.NewFakeProvider(t)
	provider.Reply(modeltest.Any(), modeltest.Reply{Text: "Answer [1]."})
	chatClient, err := chat.NewChat("models.chat", config.ChatRole{
		Protocol: api.APIOpenAICompletions,
		Endpoint: config.Endpoint{BaseURL: provider.URL(), Model: "test-chat"},
	})
	if err != nil {
		t.Fatal(err)
	}
	svc := NewAnswerService(
		&stubAnswerRetrieval{result: &types.RetrievalResult{Results: answerResults()}},
		chat.Generator(chatClient), nil, &fakeReadableDocuments{})

	if _, err := svc.Answer(callerContext(uuid.New()), answerRequest("question-content-marker", false)); err != nil {
		t.Fatalf("Answer: %v", err)
	}

	span, ok := spantest.Find(recorder.Ended(), "chat test-chat")
	if !ok {
		t.Fatal("no chat generation span")
	}
	value, ok := spantest.Attribute(span, "langfuse.observation.input")
	if !ok || !strings.Contains(value.AsString(), "question-content-marker") ||
		!strings.Contains(value.AsString(), "Điều 1. Phạm vi điều chỉnh.") {
		t.Errorf("generation input = %q (present %v), want the question and the Chunk text", value.AsString(), ok)
	}
	var output struct {
		Content string `json:"content"`
	}
	attributeJSON(t, span, "langfuse.observation.output", &output)
	if output.Content != "Answer [1]." {
		t.Errorf("generation output = %q, want the completion", output.Content)
	}
}

func TestAnAgentAnswerSpanRecordsTheQuestionAndAnswer(t *testing.T) {
	recorder := spantest.Capture(t)
	engine := &scriptedAgentEngine{result: &types.AgentResult{
		Answer:       "Answer [1].",
		Sources:      answerResults()[:1],
		FinishReason: "stop",
	}}
	svc := NewAnswerService(&forbiddenAnswerRetrieval{t}, nil, nil, nil,
		WithAgentEngine(engine))

	if _, err := svc.Answer(callerContext(uuid.New()), agentAnswerRequest("question-content-marker", false)); err != nil {
		t.Fatalf("Answer: %v", err)
	}

	span, ok := spantest.Find(recorder.Ended(), "agent answer")
	if !ok {
		t.Fatal("no span named agent answer")
	}
	if value, ok := spantest.Attribute(span, "langfuse.trace.input"); !ok || value.AsString() != "question-content-marker" {
		t.Errorf("trace input = %q (present %v), want the question", value.AsString(), ok)
	}
	if value, ok := spantest.Attribute(span, "langfuse.trace.output"); !ok || value.AsString() != "Answer [1]." {
		t.Errorf("trace output = %q (present %v), want the cleaned answer", value.AsString(), ok)
	}
}

func TestNoContentAttributeIsWrittenWhenCaptureIsOff(t *testing.T) {
	withoutContent(t)

	t.Run("pipeline", func(t *testing.T) {
		recorder := spantest.Capture(t)
		provider := modeltest.NewFakeProvider(t)
		provider.Reply(modeltest.Any(), modeltest.Reply{Text: "Answer [1]."})
		chatClient, err := chat.NewChat("models.chat", config.ChatRole{
			Protocol: api.APIOpenAICompletions,
			Endpoint: config.Endpoint{BaseURL: provider.URL(), Model: "test-chat"},
		})
		if err != nil {
			t.Fatal(err)
		}
		svc := NewAnswerService(
			&stubAnswerRetrieval{result: &types.RetrievalResult{Results: answerResults()}},
			chat.Generator(chatClient), nil, &fakeReadableDocuments{})

		if _, err := svc.Answer(callerContext(uuid.New()), answerRequest("question-content-marker", false)); err != nil {
			t.Fatalf("Answer: %v", err)
		}
		assertNoContentAttributes(t, recorder.Ended())
		spantest.AssertNoContent(t, recorder.Ended(),
			"question-content-marker", "Answer [1].", "Điều 1. Phạm vi điều chỉnh.")
	})

	t.Run("agent", func(t *testing.T) {
		recorder := spantest.Capture(t)
		engine := &scriptedAgentEngine{result: &types.AgentResult{
			Answer:       "Answer [1].",
			Sources:      answerResults()[:1],
			FinishReason: "stop",
		}}
		svc := NewAnswerService(&forbiddenAnswerRetrieval{t}, nil, nil, nil,
			WithAgentEngine(engine))

		if _, err := svc.Answer(callerContext(uuid.New()), agentAnswerRequest("question-content-marker", false)); err != nil {
			t.Fatalf("Answer: %v", err)
		}
		assertNoContentAttributes(t, recorder.Ended())
		spantest.AssertNoContent(t, recorder.Ended(), "question-content-marker", "Answer [1].")
	})
}

// assertNoContentAttributes fails when any span carries one of the four
// content attributes, whatever span it is.
func assertNoContentAttributes(t *testing.T, spans []sdktrace.ReadOnlySpan) {
	t.Helper()
	for _, span := range spans {
		for _, key := range []string{
			"langfuse.observation.input",
			"langfuse.observation.output",
			"langfuse.trace.input",
			"langfuse.trace.output",
		} {
			if value, ok := spantest.Attribute(span, key); ok {
				t.Errorf("span %q carries %s = %q with capture off", span.Name(), key, value.AsString())
			}
		}
	}
}
