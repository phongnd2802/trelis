package chat

import (
	"context"
	"encoding/json"
	"reflect"
	"testing"

	"github.com/phongnd2802/trelis/internal/types"
)

// recordingChat is a Chat that records the one call it receives and answers a
// fixed reply.
type recordingChat struct {
	model       string
	reply       *types.ChatResponse
	gotMessages []Message
	gotOptions  *ChatOptions
	calls       int
	// stream is what ChatStream returns.
	stream         <-chan types.StreamResponse
	streamMessages []Message
	streamCalls    int
}

func (c *recordingChat) Chat(_ context.Context, messages []Message, opts *ChatOptions) (*types.ChatResponse, error) {
	c.calls++
	c.gotMessages = append([]Message(nil), messages...)
	c.gotOptions = opts
	return c.reply, nil
}

func (c *recordingChat) ChatStream(_ context.Context, messages []Message, opts *ChatOptions) (<-chan types.StreamResponse, error) {
	c.streamCalls++
	c.streamMessages = append([]Message(nil), messages...)
	c.gotOptions = opts
	return c.stream, nil
}

func (c *recordingChat) GetModelName() string { return c.model }

func TestGeneratorSendsTheTurnsAsMessagesInOrder(t *testing.T) {
	reply := &types.ChatResponse{
		Content:      "Điều 1 [1].",
		FinishReason: "stop",
		Usage:        types.TokenUsage{PromptTokens: 11, CompletionTokens: 7, TotalTokens: 18},
	}
	fake := &recordingChat{model: "test-chat", reply: reply}
	turns := []types.ChatTurn{
		{Role: types.ChatRoleSystem, Content: "answer only from the sources"},
		{Role: types.ChatRoleUser, Content: "Sources:\n[1] Điều 1.\n\nQuestion: what?"},
	}

	got, err := Generator(fake).Generate(context.Background(), turns)
	if err != nil {
		t.Fatalf("Generate: %v", err)
	}
	if fake.calls != 1 {
		t.Fatalf("chat role called %d times, want once", fake.calls)
	}
	want := []Message{
		{Role: types.ChatRoleSystem, Content: turns[0].Content},
		{Role: types.ChatRoleUser, Content: turns[1].Content},
	}
	if !reflect.DeepEqual(fake.gotMessages, want) {
		t.Errorf("messages = %+v, want the turns in order %+v", fake.gotMessages, want)
	}
	if fake.gotOptions != nil {
		t.Errorf("options = %+v, want nil", fake.gotOptions)
	}
	if got != reply {
		t.Errorf("reply = %+v, want the chat role's reply returned unchanged", got)
	}
	if got.Content != reply.Content || got.Usage != reply.Usage || got.FinishReason != reply.FinishReason {
		t.Errorf("reply = %+v, want content, usage and finish reason unchanged", got)
	}
}

func TestGeneratorReturnsTheModelName(t *testing.T) {
	if got := Generator(&recordingChat{model: "test-chat"}).GetModelName(); got != "test-chat" {
		t.Errorf("GetModelName = %q, want %q", got, "test-chat")
	}
}

func TestGeneratorStreamsTheTurnsAsMessagesInOrder(t *testing.T) {
	chunks := make(chan types.StreamResponse, 1)
	chunks <- types.StreamResponse{
		ResponseType: types.ResponseTypeAnswer,
		Content:      "Điều 1 [1].",
		Done:         true,
		FinishReason: "stop",
	}
	close(chunks)
	fake := &recordingChat{model: "test-chat", stream: chunks}
	turns := []types.ChatTurn{
		{Role: types.ChatRoleSystem, Content: "answer only from the sources"},
		{Role: types.ChatRoleUser, Content: "Sources:\n[1] Điều 1.\n\nQuestion: what?"},
	}

	stream, err := Generator(fake).GenerateStream(context.Background(), turns)
	if err != nil {
		t.Fatalf("GenerateStream: %v", err)
	}
	if fake.streamCalls != 1 || fake.calls != 0 {
		t.Fatalf("chat role calls = %d stream and %d plain, want one stream call", fake.streamCalls, fake.calls)
	}
	want := []Message{
		{Role: types.ChatRoleSystem, Content: turns[0].Content},
		{Role: types.ChatRoleUser, Content: turns[1].Content},
	}
	if !reflect.DeepEqual(fake.streamMessages, want) {
		t.Errorf("messages = %+v, want the turns in order %+v", fake.streamMessages, want)
	}
	if fake.gotOptions != nil {
		t.Errorf("options = %+v, want nil", fake.gotOptions)
	}
	got := make([]types.StreamResponse, 0, 1)
	for chunk := range stream {
		got = append(got, chunk)
	}
	if len(got) != 1 || got[0].Content != "Điều 1 [1]." || !got[0].Done {
		t.Errorf("chunks = %+v, want the chat stream passed through unchanged", got)
	}
}

func TestGeneratorSendsToolMessagesAndDefinitions(t *testing.T) {
	reply := &types.ChatResponse{
		ToolCalls:    []types.LLMToolCall{{ID: "call_2", Type: "function", Function: types.FunctionCall{Name: "document_read", Arguments: `{"document_id":"d1"}`}}},
		FinishReason: "tool_calls",
	}
	fake := &recordingChat{model: "test-chat", reply: reply}
	messages := []types.ChatMessage{
		{Role: types.ChatRoleSystem, Content: "find evidence"},
		{Role: types.ChatRoleUser, Content: "what is it?"},
		{Role: types.ChatRoleAssistant, ToolCalls: []types.LLMToolCall{{
			ID: "call_1", Type: "function",
			Function: types.FunctionCall{Name: "chunk_search", Arguments: `{"query":"it"}`},
		}}},
		{Role: types.ChatRoleTool, ToolCallID: "call_1", Content: "[1] it is here"},
	}
	definitions := []types.ToolDefinition{
		{Name: "chunk_search", Description: "search", Parameters: json.RawMessage(`{"type":"object"}`)},
		{Name: "document_read", Description: "read", Parameters: json.RawMessage(`{"type":"object"}`)},
	}

	got, err := Generator(fake).GenerateWithTools(context.Background(), messages, definitions)
	if err != nil {
		t.Fatalf("GenerateWithTools: %v", err)
	}
	if got != reply {
		t.Errorf("reply = %+v, want the chat role's reply unchanged", got)
	}
	want := []Message{
		{Role: types.ChatRoleSystem, Content: "find evidence"},
		{Role: types.ChatRoleUser, Content: "what is it?"},
		{Role: types.ChatRoleAssistant, ToolCalls: []ToolCall{{
			ID: "call_1", Type: "function",
			Function: FunctionCall{Name: "chunk_search", Arguments: `{"query":"it"}`},
		}}},
		{Role: types.ChatRoleTool, ToolCallID: "call_1", Content: "[1] it is here"},
	}
	if !reflect.DeepEqual(fake.gotMessages, want) {
		t.Errorf("messages = %+v, want the tool conversation %+v", fake.gotMessages, want)
	}
	if fake.gotOptions == nil || !reflect.DeepEqual(fake.gotOptions.Tools, []Tool{
		{Type: "function", Function: FunctionDef{Name: "chunk_search", Description: "search", Parameters: json.RawMessage(`{"type":"object"}`)}},
		{Type: "function", Function: FunctionDef{Name: "document_read", Description: "read", Parameters: json.RawMessage(`{"type":"object"}`)}},
	}) {
		t.Errorf("options = %+v, want both tool definitions", fake.gotOptions)
	}

	// A forced final call offers no tools: nil options, as Generate sends.
	if _, err := Generator(fake).GenerateWithTools(context.Background(), messages, nil); err != nil {
		t.Fatalf("GenerateWithTools without tools: %v", err)
	}
	if fake.gotOptions != nil {
		t.Errorf("options without tools = %+v, want nil", fake.gotOptions)
	}
}
