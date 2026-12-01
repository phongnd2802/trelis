// Derived from WeKnora (https://github.com/Tencent/WeKnora), internal/models/chat/chat.go.
// Trelis builds a chat role from its config.ChatRole instead of a model
// catalog and database row.
// Copyright (C) 2026 Tencent. Licensed under the MIT License; see NOTICE.

// Package chat exposes the Chat interface used by the application layer and
// builds the right protocol client for a configured chat role (chat,
// extraction, judge). Every wire protocol lives under internal/models/api;
// this package only glues a role's config to its protocol client.
package chat

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/phongnd2802/trelis/internal/config"
	"github.com/phongnd2802/trelis/internal/logger"
	"github.com/phongnd2802/trelis/internal/models/api"
	"github.com/phongnd2802/trelis/internal/models/api/openaicompletions"
	"github.com/phongnd2802/trelis/internal/models/api/openairesponses"
	"github.com/phongnd2802/trelis/internal/models/providererror"
	"github.com/phongnd2802/trelis/internal/tracing"
	"github.com/phongnd2802/trelis/internal/types"
)

// Message and the other aliases below re-export the request model defined
// in internal/models/api so callers only import chat.
type (
	Message      = api.Message
	ToolCall     = api.ToolCall
	FunctionCall = api.FunctionCall
	Tool         = api.Tool
	FunctionDef  = api.FunctionDef
	ChatOptions  = api.Options
)

// Chat is one chat model role.
type Chat interface {
	// Chat performs a non-streaming chat.
	Chat(ctx context.Context, messages []Message, opts *ChatOptions) (*types.ChatResponse, error)

	// ChatStream performs a streaming chat. Drain the channel until it
	// closes: exactly one closing chunk (an answer, or an error when the
	// stream broke) has Done set and carries the tool calls, the usage and
	// the finish reason. The thinking-done marker also sets Done but does not
	// close the stream. Stopping early leaves the reader goroutine parked
	// until ctx is cancelled, so cancel ctx when abandoning a stream.
	ChatStream(ctx context.Context, messages []Message, opts *ChatOptions) (<-chan types.StreamResponse, error)

	// GetModelName returns the model name sent on the wire.
	GetModelName() string
}

// NewChat builds the protocol client for one configured chat role
// (models.chat, models.extraction or models.judge). roleKey is that role's
// config key; the bare role name is what the model-call log and provider
// errors use.
func NewChat(roleKey string, role config.ChatRole) (Chat, error) {
	endpoint, err := role.APIEndpoint("chat")
	if err != nil {
		return nil, err
	}

	var inner Chat
	switch role.Protocol {
	case api.APIOpenAICompletions:
		inner = openaicompletions.New(openaicompletions.Config{
			Endpoint: endpoint,
			Settings: api.DefaultOpenAICompletions(),
		})
	case api.APIOpenAIResponses:
		inner = openairesponses.New(openairesponses.Config{
			Endpoint: endpoint,
			Settings: api.DefaultOpenAIResponses(),
		})
	default:
		return nil, fmt.Errorf("unsupported chat api %q for model %s", role.Protocol, role.Model)
	}
	return &loggingChat{role: strings.TrimPrefix(roleKey, "models."),
		protocol: role.Protocol, price: role.Price, inner: inner}, nil
}

// loggingChat is a role's client with the one model-call line and span around
// each logical call. A chat send is not retried by the clients, so attempts is
// 1.
type loggingChat struct {
	// role names the role in the model-call line and a client-facing error:
	// the config key without its "models." prefix, so "models.chat" reads
	// as "chat".
	role     string
	protocol api.API
	price    config.Price
	inner    Chat
}

func (c *loggingChat) GetModelName() string { return c.inner.GetModelName() }

// call is the metadata every logging point shares.
func (c *loggingChat) call(start time.Time, failed bool, httpStatus int) logger.ModelCall {
	return logger.ModelCall{
		Role:       c.role,
		Model:      c.GetModelName(),
		Protocol:   string(c.protocol),
		Duration:   time.Since(start),
		Attempts:   1,
		Failed:     failed,
		HTTPStatus: httpStatus,
	}
}

func (c *loggingChat) Chat(ctx context.Context, messages []Message, opts *ChatOptions) (*types.ChatResponse, error) {
	start := time.Now()
	ctx, span := tracing.StartModelCall(ctx, c.modelCall())
	span.Input(chatInput(messages, opts))
	resp, err := c.inner.Chat(ctx, messages, opts)
	call := c.call(start, err != nil, api.HTTPStatusCode(err))
	if err == nil && resp != nil {
		if output, ok := completionOutput(resp.Content, resp.ToolCalls); ok {
			span.Output(output)
		}
		call.HasUsage = resp.Usage.PromptTokens != 0 || resp.Usage.CompletionTokens != 0
		call.HasOutputTokens = true
		call.InputTokens = resp.Usage.PromptTokens
		call.OutputTokens = resp.Usage.CompletionTokens
		call.ResponseModel = resp.ResponseModel
	}
	span.Finish(ctx, call, err)
	if err != nil {
		return nil, providererror.Wrap(c.role, err)
	}
	return resp, nil
}

// modelCall is the span metadata every chat call shares. A chat call is one
// conversation turn, so Langfuse renders it as a generation.
func (c *loggingChat) modelCall() tracing.ModelCall {
	return tracing.ModelCall{
		Role:        c.role,
		Model:       c.GetModelName(),
		Protocol:    string(c.protocol),
		Operation:   "chat",
		Observation: tracing.ObservationGeneration,
		Price:       c.price,
	}
}

func (c *loggingChat) ChatStream(ctx context.Context, messages []Message, opts *ChatOptions) (<-chan types.StreamResponse, error) {
	start := time.Now()
	ctx, span := tracing.StartModelCall(ctx, c.modelCall())
	span.Input(chatInput(messages, opts))
	inner, err := c.inner.ChatStream(ctx, messages, opts)
	if err != nil {
		call := c.call(start, true, api.HTTPStatusCode(err))
		span.Finish(ctx, call, err)
		return nil, providererror.Wrap(c.role, err)
	}

	out := make(chan types.StreamResponse)
	go func() {
		defer close(out)
		var (
			text          strings.Builder
			toolCalls     []types.LLMToolCall
			usage         *types.TokenUsage
			responseModel string
			failed        bool
			completed     bool
			cause         string
		)
	stream:
		for resp := range inner {
			if resp.ResponseType == types.ResponseTypeError {
				failed = true
				cause = "stream_error"
			}
			// Thinking is not answer text, so it never joins the output.
			if resp.ResponseType == types.ResponseTypeAnswer {
				text.WriteString(resp.Content)
			}
			if resp.Done {
				if len(resp.ToolCalls) > 0 {
					toolCalls = resp.ToolCalls
				}
				if resp.Usage != nil {
					usage = resp.Usage
				}
			}
			if resp.ResponseModel != "" {
				responseModel = resp.ResponseModel
			}
			select {
			case out <- resp:
				// Only the closing answer chunk finishes the stream; the
				// thinking-done marker also has Done set but is not a close.
				if resp.Done && resp.ResponseType == types.ResponseTypeAnswer {
					completed = true
				}
			case <-ctx.Done():
				failed = true
				cause = tracing.Cause(ctx.Err())
				// Drain so the protocol reader sees its own ctx and closes
				// instead of staying parked on a channel nobody reads.
				for range inner {
				}
				break stream
			}
		}

		call := c.call(start, failed, 0)
		// A stream whose reader closed because ctx was cancelled never reaches
		// the select above; the cancellation is the failure. Once a Done chunk
		// was forwarded the call finished, even if ctx is cancelled while the
		// inner channel closes.
		if cause == "" && !completed && ctx.Err() != nil {
			cause = tracing.Cause(ctx.Err())
			call.Failed = true
		}
		if usage != nil && (usage.PromptTokens != 0 || usage.CompletionTokens != 0) {
			call.HasUsage = true
			call.HasOutputTokens = true
			call.InputTokens = usage.PromptTokens
			call.OutputTokens = usage.CompletionTokens
		}
		call.ResponseModel = responseModel
		// The partial text of a stopped or failed stream is what the model
		// had said so far, so it is recorded along with a healthy stream's.
		if output, ok := completionOutput(text.String(), toolCalls); ok {
			span.Output(output)
		}
		span.FinishCause(ctx, call, cause)
	}()
	return out, nil
}

// chatInput is a chat call's generation input: the messages and the tool
// definitions offered, or the bare messages array when no tools are offered.
func chatInput(messages []Message, opts *ChatOptions) any {
	if opts == nil || len(opts.Tools) == 0 {
		return messages
	}
	return struct {
		Messages []Message `json:"messages"`
		Tools    []Tool    `json:"tools"`
	}{Messages: messages, Tools: opts.Tools}
}

// assistantReply is the shape Langfuse shows as a generation's output: the
// completion text and the tool calls the model asked for.
type assistantReply struct {
	Role      string              `json:"role"`
	Content   string              `json:"content"`
	ToolCalls []types.LLMToolCall `json:"tool_calls,omitempty"`
}

// completionOutput is the output of one chat call, and whether there is one:
// a reply with neither text nor a tool call carries nothing to show.
func completionOutput(content string, toolCalls []types.LLMToolCall) (assistantReply, bool) {
	if content == "" && len(toolCalls) == 0 {
		return assistantReply{}, false
	}
	return assistantReply{Role: "assistant", Content: content, ToolCalls: toolCalls}, true
}
