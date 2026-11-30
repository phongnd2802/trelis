package interfaces

import (
	"context"
	"encoding/json"

	"github.com/phongnd2802/trelis/internal/types"
)

// ApprovalRequired is an optional interface on an AgentTool whose calls wait
// for a Tool Approval before they run. The engine checks for it with a type
// assertion, so a tool that does not implement it never asks. Any tool that
// can carry content out of Trelis must implement it: both the Tool Approval
// and the Restricted Document block (ADR-0004 rule 4) key on this interface,
// so a tool without it would bypass the block.
type ApprovalRequired interface {
	// RequiresApproval reports whether a call waits for a Tool Approval.
	RequiresApproval() bool
}

// AgentTool is one tool an Agent Answer may call. A tool acts on behalf of the
// Principal in ctx (types.WithPrincipal), so the Access List is applied by the
// services it calls, never by trusting an argument.
type AgentTool interface {
	// Name is the function name the chat role calls.
	Name() string
	// Description says when to call the tool; it reaches the chat role.
	Description() string
	// Parameters is the JSON Schema of the tool's arguments.
	Parameters() json.RawMessage
	// Call runs one call on behalf of the Principal in ctx. It returns
	// *types.AgentToolError for a failure the model should see and the loop
	// should continue after; any other error fails the answer.
	Call(ctx context.Context, call types.AgentToolCall) (*types.AgentToolResult, error)
}

// ToolCaller is the chat role an Agent Answer calls: one non-streaming call
// whose messages carry tool definitions, assistant tool calls and tool
// results. The adapter in internal/models/chat satisfies it.
type ToolCaller interface {
	// GenerateWithTools sends one chat call with messages in order and the
	// tools offered. An empty tools list offers no tools, which is how the
	// step limit asks for a final answer from what was found.
	GenerateWithTools(ctx context.Context, messages []types.ChatMessage, tools []types.ToolDefinition) (*types.ChatResponse, error)

	// GetModelName returns the model name sent on the wire.
	GetModelName() string
}

// AgentTurn is one Agent Answer in progress after its first chat call. A turn
// keeps the tools its Begin snapshot took, so a server saved or deleted while
// it runs changes only the next answer.
type AgentTurn interface {
	// Run executes the remaining steps, reporting each tool call and result
	// through observe before the answer, and returns the final answer. gate
	// decides whether a tool whose AgentTool implements ApprovalRequired may
	// run; nil refuses every such call without running it. observe may be nil
	// when no events are wanted. Run must be called exactly once, because it
	// releases the External Tool snapshot Begin took.
	Run(ctx context.Context, gate ToolApprovalGate, observe func(types.AgentEvent)) (*types.AgentResult, error)
}

// AgentEngine starts Agent Answers over one tool registry.
type AgentEngine interface {
	// Begin starts an Agent Answer and makes its first chat call with the
	// registry's tools offered, so a provider rejection there is returned
	// before any Answer Event exists. offerApprovalRequired says whether that
	// first call offers the tools that need a Tool Approval: a streamed answer
	// does, a JSON answer does not (it has no channel for an approval
	// request). history, when non-nil, is the Conversation's prepared history:
	// its kept turns become earlier user and assistant messages, its summary
	// is appended to the system message, and its compaction step and usage
	// lead the answer's trace and usage.
	Begin(ctx context.Context, req *types.AnswerRequest, history *types.CompactedHistory,
		offerApprovalRequired bool) (AgentTurn, error)
}
