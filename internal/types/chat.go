// Derived from WeKnora (https://github.com/Tencent/WeKnora), internal/types/chat.go.
// Copyright (C) 2026 Tencent. Licensed under the MIT License; see NOTICE.

package types

import "encoding/json"

// TokenUsage holds token consumption statistics returned by the model API.
type TokenUsage struct {
	PromptTokens     int `json:"prompt_tokens"`
	CompletionTokens int `json:"completion_tokens"`
	TotalTokens      int `json:"total_tokens"`
}

// Add returns u plus o, field by field; the receiver is unchanged.
func (u TokenUsage) Add(o TokenUsage) TokenUsage {
	u.PromptTokens += o.PromptTokens
	u.CompletionTokens += o.CompletionTokens
	u.TotalTokens += o.TotalTokens
	return u
}

// ChatTurn is one message of a non-streaming chat call: a role and its text.
// It is the narrow shape interfaces.Generator takes, so the application layer
// sends a chat request without importing a model client.
type ChatTurn struct {
	Role    string
	Content string
}

// The chat roles a Pipeline Answer sends.
const (
	// ChatRoleSystem carries the instructions that constrain the answer to
	// its sources and their citation markers.
	ChatRoleSystem = "system"
	// ChatRoleUser carries the numbered sources and the question.
	ChatRoleUser = "user"
)

// The chat roles an Agent Answer's tool conversation adds.
const (
	// ChatRoleAssistant carries the model's tool calls for the next step.
	ChatRoleAssistant = "assistant"
	// ChatRoleTool carries one tool call's result, named by ToolCallID.
	ChatRoleTool = "tool"
)

// ChatMessage is one message of an Agent Answer's tool conversation: a
// system, user or assistant turn, or a tool turn carrying one call's result.
// It is the narrow shape interfaces.ToolCaller takes, so the agent loop never
// imports a model client.
type ChatMessage struct {
	Role    string
	Content string
	// ToolCalls are the assistant turn's tool calls; empty on other roles.
	ToolCalls []LLMToolCall
	// ToolCallID is the call a tool message answers.
	ToolCallID string
}

// ToolDefinition is one tool offered to the chat role: the function name, a
// description that says when to call it, and the JSON Schema of its
// arguments.
type ToolDefinition struct {
	Name        string
	Description string
	Parameters  json.RawMessage
}

// LLMToolCall represents a function/tool call from the LLM
type LLMToolCall struct {
	ID       string       `json:"id"`
	Type     string       `json:"type"` // "function"
	Function FunctionCall `json:"function"`
}

// FunctionCall represents the function details
type FunctionCall struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"` // JSON string
}

// ChatResponse chat response
type ChatResponse struct {
	Content string `json:"content"`
	// ReasoningContent is the reasoning a thinking model (DeepSeek, vLLM
	// reasoning parsers, ...) produced this round.
	ReasoningContent string        `json:"reasoning_content,omitempty"`
	ToolCalls        []LLMToolCall `json:"tool_calls,omitempty"`
	FinishReason     string        `json:"finish_reason,omitempty"`
	Usage            TokenUsage    `json:"usage"`
	// ResponseModel is the model the provider reported answering, when it
	// named one. It can be a snapshot behind the configured alias.
	ResponseModel string `json:"response_model,omitempty"`
}

// ResponseType is the kind of one StreamResponse.
type ResponseType string

const (
	// ResponseTypeAnswer carries answer text. The closing chunk of a healthy
	// stream is an answer chunk with Done set; a broken stream closes with an
	// error chunk instead.
	ResponseTypeAnswer ResponseType = "answer"
	// ResponseTypeThinking carries reasoning text; one Done marker closes it
	// before the first answer token. That marker is not a stream close.
	ResponseTypeThinking ResponseType = "thinking"
	// ResponseTypeToolCall announces a tool call as soon as its name is known.
	ResponseTypeToolCall ResponseType = "tool_call"
	// ResponseTypeError closes a broken stream; Content is the error.
	ResponseTypeError ResponseType = "error"
)

// StreamResponse is one chunk of a streaming chat call. A stream has exactly
// one closing chunk: the answer chunk with Done set, or the error chunk when
// the stream broke. It carries the assembled ToolCalls, the Usage and the
// FinishReason. The thinking-done marker is the only other chunk with Done
// set, and it does not close the stream; content chunks never set Done.
type StreamResponse struct {
	ID           string                 `json:"id"`
	ResponseType ResponseType           `json:"response_type"`
	Content      string                 `json:"content"`
	Done         bool                   `json:"done"`
	ToolCalls    []LLMToolCall          `json:"tool_calls,omitempty"`
	Data         map[string]interface{} `json:"data,omitempty"`
	Usage        *TokenUsage            `json:"usage,omitempty"`
	FinishReason string                 `json:"finish_reason,omitempty"`
	// ResponseModel is the model the provider reported answering, on the
	// closing Done chunk only, when it named one.
	ResponseModel string `json:"response_model,omitempty"`
}

// FinishReasonIncomplete marks a stream that broke before the provider sent a
// finish reason.
const FinishReasonIncomplete = "incomplete"
