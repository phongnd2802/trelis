package chat

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"go.opentelemetry.io/otel/codes"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"

	"github.com/phongnd2802/trelis/internal/config"
	"github.com/phongnd2802/trelis/internal/logger"
	"github.com/phongnd2802/trelis/internal/models/api"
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

func spanRole(t *testing.T, provider *modeltest.FakeProvider) config.ChatRole {
	t.Helper()
	return config.ChatRole{
		Protocol: api.APIOpenAICompletions,
		Endpoint: config.Endpoint{
			BaseURL: provider.URL(),
			Model:   "test-chat",
			Price: config.Price{
				InputPerMillion:  float64Ptr(0.15),
				OutputPerMillion: float64Ptr(0.6),
			},
		},
	}
}

func float64Ptr(v float64) *float64 { return &v }

func TestAChatCallIsOneSpanWithItsUsageAndCost(t *testing.T) {
	withoutContent(t)
	provider := modeltest.NewFakeProvider(t)
	provider.Reply(modeltest.Any(), modeltest.Reply{
		Text:  "answer",
		Usage: modeltest.Usage{Input: 1000, Output: 500},
	})
	recorder := spantest.Capture(t)
	c, err := NewChat("models.chat", spanRole(t, provider))
	if err != nil {
		t.Fatal(err)
	}

	if _, err := c.Chat(context.Background(), []Message{{Role: "user", Content: "prompt-content-marker"}}, nil); err != nil {
		t.Fatalf("Chat: %v", err)
	}

	spans := recorder.Ended()
	if len(spans) != 1 {
		t.Fatalf("recorded %d spans, want 1", len(spans))
	}
	ended := spans[0]
	if ended.Name() != "chat test-chat" {
		t.Errorf("span name = %q, want chat test-chat", ended.Name())
	}
	for key, want := range map[string]any{
		"trelis.model.role":          "chat",
		"gen_ai.request.model":       "test-chat",
		"gen_ai.operation.name":      "chat",
		"langfuse.observation.type":  "generation",
		"gen_ai.usage.input_tokens":  int64(1000),
		"gen_ai.usage.output_tokens": int64(500),
		"gen_ai.usage.cost":          0.00045,
		"trelis.model.attempts":      int64(1),
	} {
		value, ok := spantest.Attribute(ended, key)
		if !ok {
			t.Errorf("span has no %s", key)
			continue
		}
		if got := value.AsInterface(); got != want {
			t.Errorf("%s = %v, want %v", key, got, want)
		}
	}
	spantest.AssertNoContent(t, spans, "prompt-content-marker")
}

func TestAChatStreamIsOneSpanThatEndsWithItsUsage(t *testing.T) {
	provider := modeltest.NewFakeProvider(t)
	provider.Reply(modeltest.Any(), modeltest.Reply{
		Text:  "streamed answer",
		Usage: modeltest.Usage{Input: 12, Output: 7},
	})
	recorder := spantest.Capture(t)
	c, err := NewChat("models.chat", spanRole(t, provider))
	if err != nil {
		t.Fatal(err)
	}

	stream, err := c.ChatStream(context.Background(), []Message{{Role: "user", Content: "prompt-content-marker"}}, nil)
	if err != nil {
		t.Fatalf("ChatStream: %v", err)
	}
	for range stream {
	}

	spans := recorder.Ended()
	if len(spans) != 1 {
		t.Fatalf("recorded %d spans, want 1", len(spans))
	}
	ended := spans[0]
	if ended.Status().Code.String() != "Unset" {
		t.Errorf("status = %v, want unset for a healthy stream", ended.Status())
	}
	for key, want := range map[string]any{
		"gen_ai.usage.input_tokens":  int64(12),
		"gen_ai.usage.output_tokens": int64(7),
	} {
		value, ok := spantest.Attribute(ended, key)
		if !ok || value.AsInterface() != want {
			t.Errorf("%s = %v (present %v), want %v", key, value.AsInterface(), ok, want)
		}
	}
}

func TestAChatSpanCarriesTheResponseModel(t *testing.T) {
	const snapshot = "test-chat-2026-01-01"
	provider := modeltest.NewFakeProvider(t)
	provider.Reply(modeltest.Any(), modeltest.Reply{Text: "answer", Model: snapshot})
	recorder := spantest.Capture(t)
	core, logs := observer.New(zap.InfoLevel)
	ctx := logger.WithContext(context.Background(), zap.New(core))
	c, err := NewChat("models.chat", spanRole(t, provider))
	if err != nil {
		t.Fatal(err)
	}

	if _, err := c.Chat(ctx, []Message{{Role: "user", Content: "prompt"}}, nil); err != nil {
		t.Fatalf("Chat: %v", err)
	}

	spans := recorder.Ended()
	if len(spans) != 1 {
		t.Fatalf("recorded %d spans, want 1", len(spans))
	}
	value, ok := spantest.Attribute(spans[0], "gen_ai.response.model")
	if !ok || value.AsString() != snapshot {
		t.Errorf("gen_ai.response.model = %q (present %v), want %s", value.AsString(), ok, snapshot)
	}
	entries := logs.FilterMessage("model call").All()
	if len(entries) != 1 {
		t.Fatalf("logged %d model-call lines, want 1", len(entries))
	}
	if got := entries[0].ContextMap()["response_model"]; got != snapshot {
		t.Errorf("log response_model = %v, want %s", got, snapshot)
	}
}

func TestAChatSpanWithoutAResponseModelCarriesNoAttribute(t *testing.T) {
	provider := modeltest.NewFakeProvider(t)
	provider.Reply(modeltest.Any(), modeltest.Reply{Text: "answer", OmitModel: true})
	recorder := spantest.Capture(t)
	c, err := NewChat("models.chat", spanRole(t, provider))
	if err != nil {
		t.Fatal(err)
	}

	if _, err := c.Chat(context.Background(), []Message{{Role: "user", Content: "prompt"}}, nil); err != nil {
		t.Fatalf("Chat: %v", err)
	}

	spans := recorder.Ended()
	if len(spans) != 1 {
		t.Fatalf("recorded %d spans, want 1", len(spans))
	}
	if value, ok := spantest.Attribute(spans[0], "gen_ai.response.model"); ok {
		t.Errorf("span carries gen_ai.response.model = %q", value.AsString())
	}
}

func TestAChatStreamSpanCarriesTheResponseModel(t *testing.T) {
	const snapshot = "test-chat-2026-01-01"
	provider := modeltest.NewFakeProvider(t)
	provider.Reply(modeltest.Any(), modeltest.Reply{Text: "streamed answer", Model: snapshot})
	recorder := spantest.Capture(t)
	c, err := NewChat("models.chat", spanRole(t, provider))
	if err != nil {
		t.Fatal(err)
	}

	stream, err := c.ChatStream(context.Background(), []Message{{Role: "user", Content: "prompt"}}, nil)
	if err != nil {
		t.Fatalf("ChatStream: %v", err)
	}
	for range stream {
	}

	spans := recorder.Ended()
	if len(spans) != 1 {
		t.Fatalf("recorded %d spans, want 1", len(spans))
	}
	value, ok := spantest.Attribute(spans[0], "gen_ai.response.model")
	if !ok || value.AsString() != snapshot {
		t.Errorf("gen_ai.response.model = %q (present %v), want %s", value.AsString(), ok, snapshot)
	}
}

func TestAResponsesChatStreamSpanCarriesTheResponseModel(t *testing.T) {
	const snapshot = "test-chat-2026-01-01"
	cases := []struct {
		name  string
		reply modeltest.Reply
		want  bool
	}{
		{name: "snapshot", reply: modeltest.Reply{Text: "streamed answer", Model: snapshot}, want: true},
		{name: "omitted", reply: modeltest.Reply{Text: "streamed answer", OmitModel: true}, want: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			provider := modeltest.NewFakeProvider(t)
			provider.Reply(modeltest.Any(), tc.reply)
			recorder := spantest.Capture(t)
			role := spanRole(t, provider)
			role.Protocol = api.APIOpenAIResponses
			c, err := NewChat("models.chat", role)
			if err != nil {
				t.Fatal(err)
			}

			stream, err := c.ChatStream(context.Background(), []Message{{Role: "user", Content: "prompt"}}, nil)
			if err != nil {
				t.Fatalf("ChatStream: %v", err)
			}
			for range stream {
			}

			spans := recorder.Ended()
			if len(spans) != 1 {
				t.Fatalf("recorded %d spans, want 1", len(spans))
			}
			value, ok := spantest.Attribute(spans[0], "gen_ai.response.model")
			if tc.want && (!ok || value.AsString() != snapshot) {
				t.Errorf("gen_ai.response.model = %q (present %v), want %s", value.AsString(), ok, snapshot)
			}
			if !tc.want && ok {
				t.Errorf("span carries gen_ai.response.model = %q", value.AsString())
			}
		})
	}
}

func TestAnAbandonedChatStreamEndsItsSpanInError(t *testing.T) {
	withoutContent(t)
	provider := modeltest.NewFakeProvider(t)
	provider.Reply(modeltest.Any(), modeltest.Reply{Text: "streamed answer"})
	release := make(chan struct{})
	provider.StreamHold(release)
	recorder := spantest.Capture(t)
	c, err := NewChat("models.chat", spanRole(t, provider))
	if err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	stream, err := c.ChatStream(ctx, []Message{{Role: "user", Content: "prompt-content-marker"}}, nil)
	if err != nil {
		t.Fatalf("ChatStream: %v", err)
	}
	// Read the first text chunk the provider sends before its hold, then
	// abandon the stream.
	select {
	case <-stream:
	case <-time.After(5 * time.Second):
		t.Fatal("the stream produced no first chunk")
	}
	cancel()
	close(release)
	for range stream {
	}

	spans := recorder.Ended()
	if len(spans) != 1 {
		t.Fatalf("recorded %d spans, want 1", len(spans))
	}
	if got := spans[0].Status().Description; got != "canceled" {
		t.Errorf("status description = %q, want canceled", got)
	}
	spantest.AssertNoContent(t, spans, "prompt-content-marker")
}

// controlledStreamChat serves a stream the test writes, so it can cancel the
// context after the Done chunk was forwarded but before the inner channel
// closes.
type controlledStreamChat struct {
	stream chan types.StreamResponse
}

func (c *controlledStreamChat) Chat(context.Context, []Message, *ChatOptions) (*types.ChatResponse, error) {
	return nil, errors.New("controlledStreamChat: Chat is not used")
}

func (c *controlledStreamChat) ChatStream(context.Context, []Message, *ChatOptions) (<-chan types.StreamResponse, error) {
	return c.stream, nil
}

func (c *controlledStreamChat) GetModelName() string { return "test-chat" }

func TestAFinishedStreamIsNotRecordedAsCanceled(t *testing.T) {
	recorder := spantest.Capture(t)
	core, logs := observer.New(zap.InfoLevel)
	ctx, cancel := context.WithCancel(logger.WithContext(context.Background(), zap.New(core)))
	defer cancel()

	inner := &controlledStreamChat{stream: make(chan types.StreamResponse)}
	c := &loggingChat{
		role:     "chat",
		protocol: api.APIOpenAICompletions,
		inner:    inner,
	}
	stream, err := c.ChatStream(ctx, []Message{{Role: "user", Content: "prompt-content-marker"}}, nil)
	if err != nil {
		t.Fatalf("ChatStream: %v", err)
	}
	usage := types.TokenUsage{PromptTokens: 3, CompletionTokens: 4, TotalTokens: 7}
	inner.stream <- types.StreamResponse{
		ResponseType: types.ResponseTypeAnswer,
		Done:         true,
		Usage:        &usage,
		FinishReason: "stop",
	}
	select {
	case chunk, ok := <-stream:
		if !ok || !chunk.Done {
			t.Fatalf("first chunk = %+v (open %v), want the Done chunk", chunk, ok)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the stream produced no Done chunk")
	}
	// The answer service receives Done and cancels; the inner channel closes a
	// moment later. That cancellation must not turn a finished call into a
	// canceled one.
	cancel()
	close(inner.stream)
	for range stream {
	}

	spans := recorder.Ended()
	if len(spans) != 1 {
		t.Fatalf("recorded %d spans, want 1", len(spans))
	}
	if got := spans[0].Status().Code; got != codes.Unset {
		t.Errorf("span status = %v, want unset for a finished stream", got)
	}
	for key, want := range map[string]any{
		"gen_ai.usage.input_tokens":  int64(3),
		"gen_ai.usage.output_tokens": int64(4),
	} {
		value, ok := spantest.Attribute(spans[0], key)
		if !ok || value.AsInterface() != want {
			t.Errorf("%s = %v (present %v), want %v", key, value.AsInterface(), ok, want)
		}
	}

	entries := logs.FilterMessage("model call").All()
	if len(entries) != 1 {
		t.Fatalf("logged %d model-call lines, want 1", len(entries))
	}
	fields := entries[0].ContextMap()
	if fields["status"] != "ok" {
		t.Errorf("log status = %v, want ok", fields["status"])
	}
	if fields["input_tokens"] != int64(3) || fields["output_tokens"] != int64(4) {
		t.Errorf("log usage = %v/%v, want 3/4", fields["input_tokens"], fields["output_tokens"])
	}
}

func TestAThinkingDoneMarkerDoesNotFinishTheStream(t *testing.T) {
	recorder := spantest.Capture(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	inner := &controlledStreamChat{stream: make(chan types.StreamResponse)}
	c := &loggingChat{
		role:     "chat",
		protocol: api.APIOpenAICompletions,
		inner:    inner,
	}
	stream, err := c.ChatStream(ctx, []Message{{Role: "user", Content: "prompt"}}, nil)
	if err != nil {
		t.Fatalf("ChatStream: %v", err)
	}
	inner.stream <- types.StreamResponse{ResponseType: types.ResponseTypeThinking, Done: true}
	select {
	case <-stream:
	case <-time.After(5 * time.Second):
		t.Fatal("the stream produced no thinking-done chunk")
	}
	cancel()
	close(inner.stream)
	for range stream {
	}

	spans := recorder.Ended()
	if len(spans) != 1 {
		t.Fatalf("recorded %d spans, want 1", len(spans))
	}
	if got := spans[0].Status().Description; got != "canceled" {
		t.Errorf("status description = %q, want canceled after a thinking-done marker", got)
	}
}

func TestAChatFailureSpanCarriesNoContent(t *testing.T) {
	withoutContent(t)
	provider := modeltest.NewFakeProvider(t)
	provider.FailNextBody(modeltest.ChatCompletions, 500, 1, "vendor-body-marker")
	recorder := spantest.Capture(t)
	c, err := NewChat("models.chat", spanRole(t, provider))
	if err != nil {
		t.Fatal(err)
	}

	if _, err := c.Chat(context.Background(), []Message{{Role: "user", Content: "prompt-content-marker"}}, nil); err == nil {
		t.Fatal("Chat succeeded against a failing provider")
	}

	spans := recorder.Ended()
	if len(spans) != 1 {
		t.Fatalf("recorded %d spans, want 1", len(spans))
	}
	ended := spans[0]
	if got := ended.Status().Description; got != "provider_error" {
		t.Errorf("status description = %q, want provider_error", got)
	}
	if value, ok := spantest.Attribute(ended, "http.response.status_code"); !ok || value.AsInt64() != 500 {
		t.Errorf("http.response.status_code = %v (present %v), want 500", value.AsInterface(), ok)
	}
	spantest.AssertNoContent(t, spans, "prompt-content-marker", "vendor-body-marker")
}

func TestAChatCallRecordsItsMessagesToolsAndCompletion(t *testing.T) {
	provider := modeltest.NewFakeProvider(t)
	provider.Reply(modeltest.Any(), modeltest.Reply{Text: "the completion"})
	recorder := spantest.Capture(t)
	c, err := NewChat("models.chat", spanRole(t, provider))
	if err != nil {
		t.Fatal(err)
	}
	tool := Tool{Type: "function", Function: FunctionDef{
		Name:       "chunk_search",
		Parameters: json.RawMessage(`{"type":"object"}`),
	}}

	if _, err := c.Chat(context.Background(),
		[]Message{{Role: "user", Content: "prompt-content-marker"}}, &ChatOptions{Tools: []Tool{tool}}); err != nil {
		t.Fatalf("Chat: %v", err)
	}

	ended := recorder.Ended()[0]
	var input struct {
		Messages []api.Message `json:"messages"`
		Tools    []api.Tool    `json:"tools"`
	}
	readAttributeJSON(t, ended, "langfuse.observation.input", &input)
	if len(input.Messages) != 1 || input.Messages[0].Content != "prompt-content-marker" {
		t.Errorf("observation input messages = %+v, want the sent message", input.Messages)
	}
	if len(input.Tools) != 1 || input.Tools[0].Function.Name != "chunk_search" {
		t.Errorf("observation input tools = %+v, want chunk_search", input.Tools)
	}
	var output assistantReply
	readAttributeJSON(t, ended, "langfuse.observation.output", &output)
	if output.Role != "assistant" || output.Content != "the completion" {
		t.Errorf("observation output = %+v, want the completion", output)
	}
}

func TestAChatCallWithoutToolsRecordsTheBareMessagesArray(t *testing.T) {
	provider := modeltest.NewFakeProvider(t)
	provider.Reply(modeltest.Any(), modeltest.Reply{Text: "answer"})
	recorder := spantest.Capture(t)
	c, err := NewChat("models.chat", spanRole(t, provider))
	if err != nil {
		t.Fatal(err)
	}

	if _, err := c.Chat(context.Background(), []Message{{Role: "user", Content: "prompt"}}, nil); err != nil {
		t.Fatalf("Chat: %v", err)
	}

	raw, ok := spantest.Attribute(recorder.Ended()[0], "langfuse.observation.input")
	if !ok {
		t.Fatal("span has no observation input")
	}
	var messages []api.Message
	if err := json.Unmarshal([]byte(raw.AsString()), &messages); err != nil {
		t.Fatalf("observation input is not a messages array: %v (%s)", err, raw.AsString())
	}
	if len(messages) != 1 || messages[0].Role != "user" {
		t.Errorf("observation input = %+v, want the bare messages array", messages)
	}
}

func TestAChatToolCallRecordsItsToolCallsInTheOutput(t *testing.T) {
	provider := modeltest.NewFakeProvider(t)
	provider.Script(modeltest.Any(), modeltest.Call("chunk_search", `{"query":"thuế"}`))
	recorder := spantest.Capture(t)
	c, err := NewChat("models.chat", spanRole(t, provider))
	if err != nil {
		t.Fatal(err)
	}

	if _, err := c.Chat(context.Background(), []Message{{Role: "user", Content: "prompt"}}, nil); err != nil {
		t.Fatalf("Chat: %v", err)
	}

	var output assistantReply
	readAttributeJSON(t, recorder.Ended()[0], "langfuse.observation.output", &output)
	if len(output.ToolCalls) != 1 || output.ToolCalls[0].Function.Name != "chunk_search" ||
		output.ToolCalls[0].Function.Arguments != `{"query":"thuế"}` {
		t.Errorf("observation output tool calls = %+v, want the model's chunk_search call", output.ToolCalls)
	}
}

func TestAChatStreamRecordsItsAssembledOutput(t *testing.T) {
	provider := modeltest.NewFakeProvider(t)
	provider.Reply(modeltest.Any(), modeltest.Reply{Text: "streamed answer"})
	recorder := spantest.Capture(t)
	c, err := NewChat("models.chat", spanRole(t, provider))
	if err != nil {
		t.Fatal(err)
	}

	stream, err := c.ChatStream(context.Background(), []Message{{Role: "user", Content: "prompt"}}, nil)
	if err != nil {
		t.Fatalf("ChatStream: %v", err)
	}
	for range stream {
	}

	var output assistantReply
	readAttributeJSON(t, recorder.Ended()[0], "langfuse.observation.output", &output)
	if output.Content != "streamed answer" {
		t.Errorf("observation output = %q, want the assembled stream", output.Content)
	}
}

func TestAStoppedChatStreamRecordsItsPartialText(t *testing.T) {
	recorder := spantest.Capture(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	inner := &controlledStreamChat{stream: make(chan types.StreamResponse)}
	c := &loggingChat{
		role:     "chat",
		protocol: api.APIOpenAICompletions,
		inner:    inner,
	}
	stream, err := c.ChatStream(ctx, []Message{{Role: "user", Content: "prompt"}}, nil)
	if err != nil {
		t.Fatalf("ChatStream: %v", err)
	}
	inner.stream <- types.StreamResponse{
		ResponseType: types.ResponseTypeAnswer,
		Content:      "partial answer",
	}
	select {
	case <-stream:
	case <-time.After(5 * time.Second):
		t.Fatal("the stream produced no text chunk")
	}
	cancel()
	close(inner.stream)
	for range stream {
	}

	ended := recorder.Ended()[0]
	if got := ended.Status().Description; got != "canceled" {
		t.Errorf("status description = %q, want canceled", got)
	}
	var output assistantReply
	readAttributeJSON(t, ended, "langfuse.observation.output", &output)
	if output.Content != "partial answer" {
		t.Errorf("observation output = %q, want the text read before the stop", output.Content)
	}
}

func TestAChatFailureRecordsItsInputButNoOutput(t *testing.T) {
	provider := modeltest.NewFakeProvider(t)
	provider.FailNextBody(modeltest.ChatCompletions, 500, 1, "vendor-body-marker")
	recorder := spantest.Capture(t)
	c, err := NewChat("models.chat", spanRole(t, provider))
	if err != nil {
		t.Fatal(err)
	}

	if _, err := c.Chat(context.Background(), []Message{{Role: "user", Content: "prompt-content-marker"}}, nil); err == nil {
		t.Fatal("Chat succeeded against a failing provider")
	}

	ended := recorder.Ended()[0]
	input, ok := spantest.Attribute(ended, "langfuse.observation.input")
	if !ok || !strings.Contains(input.AsString(), "prompt-content-marker") {
		t.Errorf("observation input = %q (present %v), want the sent prompt", input.AsString(), ok)
	}
	if value, ok := spantest.Attribute(ended, "langfuse.observation.output"); ok {
		t.Errorf("a failed call carries observation output = %q", value.AsString())
	}
	spantest.AssertNoContent(t, recorder.Ended(), "vendor-body-marker")
}

func readAttributeJSON(t *testing.T, span sdktrace.ReadOnlySpan, key string, target any) {
	t.Helper()
	value, ok := spantest.Attribute(span, key)
	if !ok {
		t.Fatalf("span has no %s", key)
	}
	if err := json.Unmarshal([]byte(value.AsString()), target); err != nil {
		t.Fatalf("%s is not JSON: %v (%s)", key, err, value.AsString())
	}
}
