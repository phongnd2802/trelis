package chat

import (
	"context"

	"github.com/phongnd2802/trelis/internal/types"
	"github.com/phongnd2802/trelis/internal/types/interfaces"
)

// GeneratorRole is the chat model role the answers call: the Pipeline
// Answer's Generator and the Agent Answer's ToolCaller.
type GeneratorRole interface {
	interfaces.Generator
	interfaces.ToolCaller
}

// generator adapts a Chat role to the narrow contracts the application layer
// takes.
type generator struct {
	chat Chat
}

// Generator returns c as the chat model role the answers call.
func Generator(c Chat) GeneratorRole {
	return &generator{chat: c}
}

// Generate sends one non-streaming chat call with the turns in order.
func (g *generator) Generate(ctx context.Context, turns []types.ChatTurn) (*types.ChatResponse, error) {
	return g.chat.Chat(ctx, generatorMessages(turns), nil)
}

// GenerateWithTools sends one non-streaming chat call with the tool
// conversation in order and the definitions offered. No definitions means no
// tools offered, which is the step limit's final call.
func (g *generator) GenerateWithTools(ctx context.Context, messages []types.ChatMessage,
	tools []types.ToolDefinition,
) (*types.ChatResponse, error) {
	converted := make([]Message, len(messages))
	for i, message := range messages {
		converted[i] = Message{
			Role:       message.Role,
			Content:    message.Content,
			ToolCallID: message.ToolCallID,
		}
		for _, call := range message.ToolCalls {
			converted[i].ToolCalls = append(converted[i].ToolCalls, ToolCall{
				ID:       call.ID,
				Type:     call.Type,
				Function: FunctionCall{Name: call.Function.Name, Arguments: call.Function.Arguments},
			})
		}
	}
	if len(tools) == 0 {
		return g.chat.Chat(ctx, converted, nil)
	}
	definitions := make([]Tool, len(tools))
	for i, tool := range tools {
		definitions[i] = Tool{
			Type: "function",
			Function: FunctionDef{
				Name:        tool.Name,
				Description: tool.Description,
				Parameters:  tool.Parameters,
			},
		}
	}
	return g.chat.Chat(ctx, converted, &ChatOptions{Tools: definitions})
}

// GenerateStream sends one streaming chat call with the turns in order. The
// caller drains the channel until it closes, as ChatStream documents.
func (g *generator) GenerateStream(ctx context.Context, turns []types.ChatTurn) (<-chan types.StreamResponse, error) {
	return g.chat.ChatStream(ctx, generatorMessages(turns), nil)
}

// generatorMessages maps the application layer's turns to chat messages.
func generatorMessages(turns []types.ChatTurn) []Message {
	messages := make([]Message, len(turns))
	for i, turn := range turns {
		messages[i] = Message{Role: turn.Role, Content: turn.Content}
	}
	return messages
}

// GetModelName returns the model name sent on the wire.
func (g *generator) GetModelName() string { return g.chat.GetModelName() }
