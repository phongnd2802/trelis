package service

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/google/uuid"
	"go.uber.org/zap"

	"github.com/phongnd2802/trelis/internal/application/repository"
	"github.com/phongnd2802/trelis/internal/db"
	apperrors "github.com/phongnd2802/trelis/internal/errors"
	"github.com/phongnd2802/trelis/internal/logger"
	"github.com/phongnd2802/trelis/internal/types"
	"github.com/phongnd2802/trelis/internal/types/interfaces"
)

// toolApprovalService resolves and reads Tool Approvals, and builds the gate
// each streamed Agent Answer waits on. A gate waits in process, as the answer
// stream does (ADR-0010): the answer ID is the hub key, and the approval row
// is in Postgres so a reconnect can read it.
type toolApprovalService struct {
	store db.Store
	repo  interfaces.ToolApprovalRepository
	// timeout bounds how long one gate waits, from mcp.approval_timeout.
	timeout time.Duration

	// waiters maps a pending approval ID to the channel its gate waits on,
	// signalled after a decision commits.
	mu      sync.Mutex
	waiters map[uuid.UUID]chan struct{}
}

// NewToolApprovalService returns the Tool Approval use cases and gate
// factory. timeout is mcp.approval_timeout, which bounds every wait.
func NewToolApprovalService(store db.Store, repo interfaces.ToolApprovalRepository,
	timeout time.Duration,
) interfaces.ToolApprovalManager {
	return &toolApprovalService{
		store:   store,
		repo:    repo,
		timeout: timeout,
		waiters: make(map[uuid.UUID]chan struct{}),
	}
}

// Gate returns the gate of one streamed Agent Answer.
func (s *toolApprovalService) Gate(principalID, answerID uuid.UUID,
	conversationID *uuid.UUID,
) interfaces.ToolApprovalGate {
	return &toolApprovalGate{
		service:        s,
		principalID:    principalID,
		answerID:       answerID,
		conversationID: conversationID,
	}
}

// Get returns the caller's Tool Approval.
func (s *toolApprovalService) Get(ctx context.Context, id uuid.UUID) (*types.ToolApproval, error) {
	principal, err := caller(ctx)
	if err != nil {
		return nil, err
	}
	approval, err := s.repo.GetToolApproval(ctx, principal.ID, id)
	if errors.Is(err, repository.ErrToolApprovalNotFound) {
		return nil, errToolApprovalNotFound()
	}
	if err != nil {
		return nil, err
	}
	return approval, nil
}

// Resolve approves or rejects the caller's pending Tool Approval in one
// transaction. An approval owned by another Principal is the same not-found
// answer as an unknown one; one that is no longer pending or has expired is a
// conflict. Approving with remember also allows the tool for the rest of the
// Conversation, which needs one.
func (s *toolApprovalService) Resolve(ctx context.Context, id uuid.UUID,
	resolution types.ToolApprovalResolution,
) (*types.ToolApproval, error) {
	principal, err := caller(ctx)
	if err != nil {
		return nil, err
	}
	if err := resolution.Validate(); err != nil {
		return nil, apperrors.NewValidationError(err.Error())
	}
	var resolved *types.ToolApproval
	err = s.store.ExecTx(ctx, func(ctx context.Context) error {
		approval, err := s.repo.GetToolApproval(ctx, principal.ID, id)
		if errors.Is(err, repository.ErrToolApprovalNotFound) {
			return errToolApprovalNotFound()
		}
		if err != nil {
			return err
		}
		if resolution.Decision == types.ToolApprovalDecisionApprove &&
			resolution.Remember && approval.ConversationID == nil {
			return apperrors.NewValidationError(
				"remember needs a Tool Approval that belongs to a Conversation")
		}
		status := types.ToolApprovalRejected
		if resolution.Decision == types.ToolApprovalDecisionApprove {
			status = types.ToolApprovalApproved
		}
		resolved, err = s.repo.ResolveToolApproval(ctx, principal.ID, id, status, resolution.Remember)
		if errors.Is(err, repository.ErrToolApprovalNotPending) {
			return apperrors.NewConflictError("Tool Approval is no longer pending")
		}
		if err != nil {
			return err
		}
		if status == types.ToolApprovalApproved && resolution.Remember {
			if err := s.repo.AllowToolForConversation(ctx, *approval.ConversationID, approval.Tool); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	s.signal(resolved.ID)
	logger.Ctx(ctx).Info("tool approval resolved",
		zap.Stringer("approval", resolved.ID),
		zap.Stringer("answer", resolved.AnswerID),
		zap.String("tool", resolved.Tool),
		zap.String("status", string(resolved.Status)),
	)
	return resolved, nil
}

// toolApprovalGate is one streamed answer's gate: it asks for approvals as its
// Principal and sees the Conversation that allowances apply to.
type toolApprovalGate struct {
	service        *toolApprovalService
	principalID    uuid.UUID
	answerID       uuid.UUID
	conversationID *uuid.UUID
}

// Request stores the approval, or returns nil when the Conversation already
// allows the tool.
func (g *toolApprovalGate) Request(ctx context.Context,
	request types.ToolApprovalRequest,
) (*types.ToolApproval, error) {
	if g.conversationID != nil {
		allowed, err := g.service.repo.ConversationAllowsTool(ctx, *g.conversationID, request.Tool)
		if err != nil {
			return nil, err
		}
		if allowed {
			return nil, nil
		}
	}
	approval, err := g.service.repo.InsertToolApproval(ctx, &types.ToolApproval{
		PrincipalID:    g.principalID,
		AnswerID:       g.answerID,
		ConversationID: g.conversationID,
		CallID:         request.CallID,
		Tool:           request.Tool,
		Arguments:      request.Arguments,
		ExpiresAt:      time.Now().Add(g.service.timeout),
	})
	if err != nil {
		return nil, err
	}
	return approval, nil
}

// Wait blocks until the approval is settled, it expires, or ctx ends. A
// cancelled ctx still marks a pending approval expired, with a context that
// is not cancelled, so the row does not stay pending after its answer is gone.
func (g *toolApprovalGate) Wait(ctx context.Context, id uuid.UUID) (types.ToolApprovalStatus, error) {
	waiter := g.service.addWaiter(id)
	defer g.service.removeWaiter(id)

	// Reading and expiring use a context that is not cancelled: a stream that
	// ended must still settle the row, not leave it pending.
	readCtx := context.WithoutCancel(ctx)
	approval, err := g.service.repo.GetToolApproval(readCtx, g.principalID, id)
	if err != nil {
		return "", err
	}
	if approval.Status != types.ToolApprovalPending {
		// A decision committed before this wait started.
		return approval.Status, nil
	}

	remaining := time.Until(approval.ExpiresAt)
	if remaining <= 0 {
		return g.expireAndLog(readCtx, id, approval)
	}
	timer := time.NewTimer(remaining)
	defer timer.Stop()

	select {
	case <-waiter:
		settled, err := g.service.repo.GetToolApproval(readCtx, g.principalID, id)
		if err != nil {
			return "", err
		}
		return settled.Status, nil
	case <-timer.C:
		return g.expireAndLog(readCtx, id, approval)
	case <-ctx.Done():
		status, _, err := g.expire(readCtx, id)
		if err != nil {
			return "", err
		}
		logger.Ctx(ctx).Info("tool approval wait stopped",
			zap.Stringer("approval", id),
			zap.Stringer("answer", g.answerID),
			zap.String("tool", approval.Tool),
			zap.String("status", string(status)),
		)
		return status, nil
	}
}

// expireAndLog marks the approval expired and records it when this wait wrote
// the expiry. A decision that won the race is returned as its stored status
// and logged by the decision's own resolve path.
func (g *toolApprovalGate) expireAndLog(ctx context.Context, id uuid.UUID,
	approval *types.ToolApproval,
) (types.ToolApprovalStatus, error) {
	status, expired, err := g.expire(ctx, id)
	if err == nil && expired {
		g.logExpired(ctx, approval)
	}
	return status, err
}

// expire marks the approval expired unless a decision settled it first, in
// which case the stored status is the one the call uses and expired is false.
func (g *toolApprovalGate) expire(ctx context.Context, id uuid.UUID) (
	status types.ToolApprovalStatus, expired bool, err error,
) {
	_, err = g.service.repo.ExpireToolApproval(ctx, id)
	if err == nil {
		return types.ToolApprovalExpired, true, nil
	}
	if !errors.Is(err, repository.ErrToolApprovalNotPending) {
		return "", false, err
	}
	settled, err := g.service.repo.GetToolApproval(ctx, g.principalID, id)
	if err != nil {
		return "", false, fmt.Errorf("read the Tool Approval that settled first: %w", err)
	}
	return settled.Status, false, nil
}

// logExpired records one expiry, with IDs and the tool name only.
func (g *toolApprovalGate) logExpired(ctx context.Context, approval *types.ToolApproval) {
	logger.Ctx(ctx).Info("tool approval expired",
		zap.Stringer("approval", approval.ID),
		zap.Stringer("answer", g.answerID),
		zap.String("tool", approval.Tool),
	)
}

// addWaiter registers the channel a gate waits on and returns it. Registering
// before the first read is what closes the gap between a decision and the
// wait: a decision that commits later signals this channel, and one that
// committed earlier is seen by the read.
func (s *toolApprovalService) addWaiter(id uuid.UUID) chan struct{} {
	s.mu.Lock()
	defer s.mu.Unlock()
	if waiter, ok := s.waiters[id]; ok {
		return waiter
	}
	waiter := make(chan struct{}, 1)
	s.waiters[id] = waiter
	return waiter
}

func (s *toolApprovalService) removeWaiter(id uuid.UUID) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.waiters, id)
}

// signal wakes the gate waiting on id, if any. A decision for another process
// has no waiting gate here and is simply read by the next GET.
func (s *toolApprovalService) signal(id uuid.UUID) {
	s.mu.Lock()
	defer s.mu.Unlock()
	waiter, ok := s.waiters[id]
	if !ok {
		return
	}
	select {
	case waiter <- struct{}{}:
	default:
	}
}

// errToolApprovalNotFound is what every route answers for a Tool Approval
// that is missing or another Principal's: one body, so the caller learns
// nothing about which it was.
func errToolApprovalNotFound() error {
	return apperrors.NewNotFoundError("Tool Approval not found")
}
