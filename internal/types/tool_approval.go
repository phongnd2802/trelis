package types

import (
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
)

// ToolApprovalStatus is where one Tool Approval stands.
type ToolApprovalStatus string

const (
	// ToolApprovalPending is an approval the asking Principal has not
	// answered yet.
	ToolApprovalPending ToolApprovalStatus = "pending"
	// ToolApprovalApproved lets the call run.
	ToolApprovalApproved ToolApprovalStatus = "approved"
	// ToolApprovalRejected refuses the call.
	ToolApprovalRejected ToolApprovalStatus = "rejected"
	// ToolApprovalExpired is a pending approval nobody answered in time, or
	// whose answer's generation ended first.
	ToolApprovalExpired ToolApprovalStatus = "expired"
)

// ToolApproval is a Principal's yes or no to one External Tool call, given
// before the call runs. The approval belongs to the answer that asked and to
// its Conversation when it has one.
type ToolApproval struct {
	ID       uuid.UUID `json:"id"`
	AnswerID uuid.UUID `json:"answer_id"`
	// ConversationID is nil when the answer had no Conversation; remember
	// then has nowhere to apply.
	ConversationID *uuid.UUID `json:"conversation_id"`
	CallID         string     `json:"call_id"`
	// Tool is the agent-facing External Tool name, <server>__<tool>.
	Tool string `json:"tool"`
	// Arguments is the exact JSON the model passed to the tool.
	Arguments json.RawMessage    `json:"arguments" swaggertype:"object"`
	Status    ToolApprovalStatus `json:"status"`
	// Remember is whether the decision also allows this tool for the rest of
	// the Conversation.
	Remember   bool       `json:"remember"`
	CreatedAt  time.Time  `json:"created_at"`
	ExpiresAt  time.Time  `json:"expires_at"`
	ResolvedAt *time.Time `json:"resolved_at"`
	// PrincipalID is the asking Principal, never sent to a client.
	PrincipalID uuid.UUID `json:"-"`
}

// ToolApprovalRequest is one call an Agent Answer asks a Tool Approval gate
// about: the model's call ID, the External Tool name and its exact arguments.
type ToolApprovalRequest struct {
	CallID    string
	Tool      string
	Arguments json.RawMessage
}

// ToolApprovalDecision is how the asking Principal answers a Tool Approval.
type ToolApprovalDecision string

const (
	// ToolApprovalDecisionApprove lets the call run.
	ToolApprovalDecisionApprove ToolApprovalDecision = "approve"
	// ToolApprovalDecisionReject refuses the call.
	ToolApprovalDecisionReject ToolApprovalDecision = "reject"
)

// ToolApprovalResolution is the body of POST /tool-approvals/{id}: the
// decision and whether it also allows the tool for the rest of the
// Conversation.
type ToolApprovalResolution struct {
	Decision ToolApprovalDecision `json:"decision"`
	Remember bool                 `json:"remember"`
}

// Validate checks the decision and returns the message fit for the client.
// Remember is valid only with an approve: a reject grants nothing, so a
// reject that carries it is a bad request rather than a stored yes to a
// question that was answered no.
func (r *ToolApprovalResolution) Validate() error {
	switch r.Decision {
	case ToolApprovalDecisionApprove:
		return nil
	case ToolApprovalDecisionReject:
		if r.Remember {
			return errors.New("remember applies only to approve")
		}
		return nil
	default:
		return fmt.Errorf("decision must be %q or %q, got %q",
			ToolApprovalDecisionApprove, ToolApprovalDecisionReject, r.Decision)
	}
}
