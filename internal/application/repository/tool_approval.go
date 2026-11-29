package repository

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/phongnd2802/trelis/internal/db"
	"github.com/phongnd2802/trelis/internal/db/sqlc"
	"github.com/phongnd2802/trelis/internal/types"
	"github.com/phongnd2802/trelis/internal/types/interfaces"
)

// ErrToolApprovalNotFound means no Tool Approval matched, or the Principal
// asking does not own the one that did.
var ErrToolApprovalNotFound = errors.New("tool approval not found")

// ErrToolApprovalNotPending means the Tool Approval exists but the guarded
// update matched nothing: another decision settled it or it has expired.
var ErrToolApprovalNotPending = errors.New("tool approval is not pending")

type toolApprovalRepository struct {
	store db.Store
}

// NewToolApprovalRepository returns a ToolApprovalRepository on store.
func NewToolApprovalRepository(store db.Store) interfaces.ToolApprovalRepository {
	return &toolApprovalRepository{store: store}
}

// InsertToolApproval stores approval as pending and returns it with the ID
// and timestamps Postgres assigned.
func (r *toolApprovalRepository) InsertToolApproval(ctx context.Context,
	approval *types.ToolApproval,
) (*types.ToolApproval, error) {
	arguments := approval.Arguments
	if len(arguments) == 0 {
		arguments = json.RawMessage(`{}`)
	}
	row, err := r.store.Querier(ctx).InsertToolApproval(ctx, sqlc.InsertToolApprovalParams{
		PrincipalID:    approval.PrincipalID,
		AnswerID:       approval.AnswerID,
		ConversationID: conversationUUID(approval.ConversationID),
		CallID:         approval.CallID,
		Tool:           approval.Tool,
		Arguments:      arguments,
		ExpiresAt:      approval.ExpiresAt,
	})
	if err != nil {
		return nil, fmt.Errorf("insert tool approval for answer %s: %w", approval.AnswerID, err)
	}
	inserted := fromToolApprovalRow(row)
	return &inserted, nil
}

// GetToolApproval returns the approval when principalID owns it.
func (r *toolApprovalRepository) GetToolApproval(ctx context.Context, principalID, id uuid.UUID) (
	*types.ToolApproval, error,
) {
	row, err := r.store.Querier(ctx).GetToolApproval(ctx, sqlc.GetToolApprovalParams{
		ID:          id,
		PrincipalID: principalID,
	})
	if errors.Is(err, db.ErrNotFound) {
		return nil, ErrToolApprovalNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("tool approval %s: %w", id, err)
	}
	approval := fromToolApprovalRow(row)
	return &approval, nil
}

// ResolveToolApproval settles the approval only while principalID owns it, it
// is pending and it has not expired.
func (r *toolApprovalRepository) ResolveToolApproval(ctx context.Context, principalID, id uuid.UUID,
	status types.ToolApprovalStatus, remember bool,
) (*types.ToolApproval, error) {
	row, err := r.store.Querier(ctx).ResolveToolApproval(ctx, sqlc.ResolveToolApprovalParams{
		Status:      string(status),
		Remember:    remember,
		ID:          id,
		PrincipalID: principalID,
	})
	if errors.Is(err, db.ErrNotFound) {
		return nil, ErrToolApprovalNotPending
	}
	if err != nil {
		return nil, fmt.Errorf("resolve tool approval %s: %w", id, err)
	}
	resolved := fromToolApprovalRow(row)
	return &resolved, nil
}

// ExpireToolApproval marks the approval expired only while it is pending.
func (r *toolApprovalRepository) ExpireToolApproval(ctx context.Context, id uuid.UUID) (
	*types.ToolApproval, error,
) {
	row, err := r.store.Querier(ctx).ExpireToolApproval(ctx, id)
	if errors.Is(err, db.ErrNotFound) {
		return nil, ErrToolApprovalNotPending
	}
	if err != nil {
		return nil, fmt.Errorf("expire tool approval %s: %w", id, err)
	}
	expired := fromToolApprovalRow(row)
	return &expired, nil
}

// AllowToolForConversation allows tool for the rest of the Conversation. A
// repeated allowance is a no-op.
func (r *toolApprovalRepository) AllowToolForConversation(ctx context.Context,
	conversationID uuid.UUID, tool string,
) error {
	err := r.store.Querier(ctx).InsertConversationToolAllowance(ctx, sqlc.InsertConversationToolAllowanceParams{
		ConversationID: conversationID,
		Tool:           tool,
	})
	if err != nil {
		return fmt.Errorf("allow tool %q for conversation %s: %w", tool, conversationID, err)
	}
	return nil
}

// ConversationAllowsTool reports whether tool is already allowed for the
// Conversation.
func (r *toolApprovalRepository) ConversationAllowsTool(ctx context.Context,
	conversationID uuid.UUID, tool string,
) (bool, error) {
	allowed, err := r.store.Querier(ctx).ConversationAllowsTool(ctx, sqlc.ConversationAllowsToolParams{
		ConversationID: conversationID,
		Tool:           tool,
	})
	if err != nil {
		return false, fmt.Errorf("check tool %q for conversation %s: %w", tool, conversationID, err)
	}
	return allowed, nil
}

// conversationUUID renders a nullable Conversation ID for a query parameter.
func conversationUUID(id *uuid.UUID) pgtype.UUID {
	if id == nil {
		return pgtype.UUID{}
	}
	return pgtype.UUID{Bytes: *id, Valid: true}
}

func fromToolApprovalRow(row sqlc.ToolApproval) types.ToolApproval {
	approval := types.ToolApproval{
		ID:          row.ID,
		PrincipalID: row.PrincipalID,
		AnswerID:    row.AnswerID,
		CallID:      row.CallID,
		Tool:        row.Tool,
		Arguments:   json.RawMessage(row.Arguments),
		Status:      types.ToolApprovalStatus(row.Status),
		Remember:    row.Remember,
		CreatedAt:   row.CreatedAt,
		ExpiresAt:   row.ExpiresAt,
		ResolvedAt:  row.ResolvedAt,
	}
	if row.ConversationID.Valid {
		id := uuid.UUID(row.ConversationID.Bytes)
		approval.ConversationID = &id
	}
	if approval.Arguments == nil {
		approval.Arguments = json.RawMessage(`{}`)
	}
	// An approval whose expiry passed while no gate was left to expire it
	// reads as expired: it can no longer be resolved, and a client should not
	// see a pending request that can never be answered. The read writes
	// nothing; only a gate's expiry updates the stored status.
	if approval.Status == types.ToolApprovalPending && !approval.ExpiresAt.After(time.Now()) {
		approval.Status = types.ToolApprovalExpired
	}
	return approval
}
