package interfaces

import (
	"context"

	"github.com/google/uuid"

	"github.com/phongnd2802/trelis/internal/types"
)

// ToolApprovalGate decides whether one External Tool call of a streamed Agent
// Answer may run. The gate is bound to the Principal asking, the answer and
// its Conversation, so a request carries only what the model chose.
type ToolApprovalGate interface {
	// Request stores the approval for request and returns it once the row
	// exists, or returns a nil approval when the tool is already allowed for
	// the Conversation and the call may run at once. The turn emits
	// tool_approval after this returns and before it calls Wait.
	Request(ctx context.Context, request types.ToolApprovalRequest) (*types.ToolApproval, error)

	// Wait blocks until the approval is resolved, it expires, or ctx ends,
	// and returns its final status. An expiry is written only while the
	// approval is still pending; when a decision won that race Wait returns
	// the decision's status instead.
	Wait(ctx context.Context, id uuid.UUID) (types.ToolApprovalStatus, error)
}

// ToolApprovalGateFactory builds the gate of one streamed Agent Answer. The
// answer ID exists only after the answer's events hub entry, so the factory is
// called then.
type ToolApprovalGateFactory interface {
	// Gate returns the gate for one answer, bound to its asking Principal, its
	// ID and its Conversation when it has one.
	Gate(principalID, answerID uuid.UUID, conversationID *uuid.UUID) ToolApprovalGate
}

// ToolApprovalService reads and resolves Tool Approvals for the HTTP routes.
// Every method is scoped to the Principal in ctx, so another Principal's
// approval is the same not-found answer as an unknown one.
type ToolApprovalService interface {
	// Get returns the caller's Tool Approval.
	Get(ctx context.Context, id uuid.UUID) (*types.ToolApproval, error)

	// Resolve approves or rejects the caller's pending Tool Approval in one
	// transaction, inserting the Conversation allowance when an approval is
	// remembered. An approval owned by another Principal is the same
	// not-found answer as an unknown one; one that is no longer pending or
	// has expired is a conflict.
	Resolve(ctx context.Context, id uuid.UUID,
		resolution types.ToolApprovalResolution) (*types.ToolApproval, error)
}

// ToolApprovalManager is the one Tool Approval service a process wires: the
// HTTP routes' reads and decisions, and the gate factory the answer service
// builds each streamed answer's gate from.
type ToolApprovalManager interface {
	ToolApprovalService
	ToolApprovalGateFactory
}

// ToolApprovalRepository persists Tool Approvals and the per-Conversation
// tool allowances. Every method that reads or settles an approval takes the
// Principal, so a foreign approval matches no row.
type ToolApprovalRepository interface {
	// InsertToolApproval stores approval as pending and returns it with the
	// ID, CreatedAt and ResolvedAt Postgres assigned.
	InsertToolApproval(ctx context.Context, approval *types.ToolApproval) (*types.ToolApproval, error)
	// GetToolApproval returns the approval when principalID owns it;
	// ErrToolApprovalNotFound covers an unknown ID and another Principal's
	// approval alike.
	GetToolApproval(ctx context.Context, principalID, id uuid.UUID) (*types.ToolApproval, error)
	// ResolveToolApproval updates the approval only while principalID owns it,
	// it is pending and it has not expired. A row that no longer matches is
	// ErrToolApprovalNotPending, so a second decision cannot overwrite the
	// first or revive an expired approval.
	ResolveToolApproval(ctx context.Context, principalID, id uuid.UUID,
		status types.ToolApprovalStatus, remember bool) (*types.ToolApproval, error)
	// ExpireToolApproval marks the approval expired only while it is pending.
	// A row that no longer matches is ErrToolApprovalNotPending, which means a
	// decision won the race.
	ExpireToolApproval(ctx context.Context, id uuid.UUID) (*types.ToolApproval, error)
	// AllowToolForConversation allows tool for the rest of the Conversation.
	// Inserting an allowance twice is not an error.
	AllowToolForConversation(ctx context.Context, conversationID uuid.UUID, tool string) error
	// ConversationAllowsTool reports whether tool is already allowed for the
	// Conversation.
	ConversationAllowsTool(ctx context.Context, conversationID uuid.UUID, tool string) (bool, error)
}
