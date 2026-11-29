package repository

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/phongnd2802/trelis/internal/types"
	"github.com/phongnd2802/trelis/internal/types/interfaces"
)

// pendingApproval inserts one pending Tool Approval and fails the test when
// the insert does. expiresIn sets how long it stays pending.
func pendingApproval(t *testing.T, repo interfaces.ToolApprovalRepository,
	principalID, conversationID uuid.UUID, tool string, expiresIn time.Duration,
) *types.ToolApproval {
	t.Helper()
	var conversation *uuid.UUID
	if conversationID != uuid.Nil {
		conversation = &conversationID
	}
	approval, err := repo.InsertToolApproval(context.Background(), &types.ToolApproval{
		PrincipalID:    principalID,
		AnswerID:       uuid.New(),
		ConversationID: conversation,
		CallID:         "call_1",
		Tool:           tool,
		Arguments:      json.RawMessage(`{"code":"ABCD"}`),
		ExpiresAt:      time.Now().Add(expiresIn),
	})
	if err != nil {
		t.Fatalf("InsertToolApproval: %v", err)
	}
	return approval
}

func TestInsertToolApprovalThenGetItByOwner(t *testing.T) {
	s, ids := seeded(t)
	conversation, err := NewConversationRepository(s).CreateConversation(context.Background(), ids["alice"])
	if err != nil {
		t.Fatalf("CreateConversation: %v", err)
	}
	repo := NewToolApprovalRepository(s)
	approval := pendingApproval(t, repo, ids["alice"], conversation.ID, "docs__lookup", time.Minute)

	if approval.ID == uuid.Nil || approval.CreatedAt.IsZero() || approval.Status != types.ToolApprovalPending ||
		approval.Remember || approval.ResolvedAt != nil {
		t.Errorf("approval = %+v, want a pending row with its id and created_at", approval)
	}
	if approval.ConversationID == nil || *approval.ConversationID != conversation.ID {
		t.Errorf("conversation_id = %v, want %s", approval.ConversationID, conversation.ID)
	}

	got, err := repo.GetToolApproval(context.Background(), ids["alice"], approval.ID)
	if err != nil {
		t.Fatalf("GetToolApproval by owner: %v", err)
	}
	if got.ID != approval.ID || got.AnswerID != approval.AnswerID || got.CallID != "call_1" ||
		got.Tool != "docs__lookup" || string(got.Arguments) != `{"code": "ABCD"}` {
		t.Errorf("got %+v, want the inserted approval", got)
	}

	if _, err := repo.GetToolApproval(context.Background(), ids["bob"], approval.ID); !errors.Is(err, ErrToolApprovalNotFound) {
		t.Errorf("GetToolApproval by another Principal = %v, want ErrToolApprovalNotFound", err)
	}
	if _, err := repo.GetToolApproval(context.Background(), ids["alice"], uuid.New()); !errors.Is(err, ErrToolApprovalNotFound) {
		t.Errorf("GetToolApproval of an unknown id = %v, want ErrToolApprovalNotFound", err)
	}
}

func TestResolveToolApprovalMatchesOnlyItsOwnerAndOnlyWhilePending(t *testing.T) {
	s, ids := seeded(t)
	repo := NewToolApprovalRepository(s)
	approval := pendingApproval(t, repo, ids["alice"], uuid.Nil, "docs__lookup", time.Minute)

	if _, err := repo.ResolveToolApproval(context.Background(), ids["bob"], approval.ID,
		types.ToolApprovalApproved, false); !errors.Is(err, ErrToolApprovalNotPending) {
		t.Errorf("resolve by another Principal = %v, want ErrToolApprovalNotPending", err)
	}

	approved, err := repo.ResolveToolApproval(context.Background(), ids["alice"], approval.ID,
		types.ToolApprovalApproved, true)
	if err != nil {
		t.Fatalf("resolve by owner: %v", err)
	}
	if approved.Status != types.ToolApprovalApproved || !approved.Remember ||
		approved.ResolvedAt == nil || approved.ResolvedAt.IsZero() {
		t.Errorf("resolved = %+v, want approved with remember and resolved_at", approved)
	}

	if _, err := repo.ResolveToolApproval(context.Background(), ids["alice"], approval.ID,
		types.ToolApprovalRejected, false); !errors.Is(err, ErrToolApprovalNotPending) {
		t.Errorf("second resolve = %v, want ErrToolApprovalNotPending", err)
	}
	settled, err := repo.GetToolApproval(context.Background(), ids["alice"], approval.ID)
	if err != nil {
		t.Fatalf("GetToolApproval after the second resolve: %v", err)
	}
	if settled.Status != types.ToolApprovalApproved || !settled.Remember {
		t.Errorf("stored approval = %+v, want the first decision kept", settled)
	}
}

func TestResolveToolApprovalRefusesAnExpiredApproval(t *testing.T) {
	s, ids := seeded(t)
	repo := NewToolApprovalRepository(s)
	approval := pendingApproval(t, repo, ids["alice"], uuid.Nil, "docs__lookup", -time.Second)

	if _, err := repo.ResolveToolApproval(context.Background(), ids["alice"], approval.ID,
		types.ToolApprovalApproved, false); !errors.Is(err, ErrToolApprovalNotPending) {
		t.Errorf("resolve after expiry = %v, want ErrToolApprovalNotPending", err)
	}
	got, err := repo.GetToolApproval(context.Background(), ids["alice"], approval.ID)
	if err != nil {
		t.Fatalf("GetToolApproval: %v", err)
	}
	if got.Status != types.ToolApprovalExpired {
		t.Errorf("status = %q, want a past-expiry pending approval to read as expired", got.Status)
	}
	if got.ResolvedAt != nil {
		t.Errorf("resolved_at = %v, want the read to write nothing", got.ResolvedAt)
	}
}

func TestExpireToolApprovalMatchesOnlyWhilePending(t *testing.T) {
	s, ids := seeded(t)
	repo := NewToolApprovalRepository(s)
	approval := pendingApproval(t, repo, ids["alice"], uuid.Nil, "docs__lookup", time.Minute)

	expired, err := repo.ExpireToolApproval(context.Background(), approval.ID)
	if err != nil {
		t.Fatalf("ExpireToolApproval: %v", err)
	}
	if expired.Status != types.ToolApprovalExpired || expired.ResolvedAt == nil {
		t.Errorf("expired = %+v, want expired with resolved_at", expired)
	}
	if _, err := repo.ExpireToolApproval(context.Background(), approval.ID); !errors.Is(err, ErrToolApprovalNotPending) {
		t.Errorf("expire twice = %v, want ErrToolApprovalNotPending", err)
	}

	settled := pendingApproval(t, repo, ids["alice"], uuid.Nil, "docs__search", time.Minute)
	if _, err := repo.ResolveToolApproval(context.Background(), ids["alice"], settled.ID,
		types.ToolApprovalRejected, false); err != nil {
		t.Fatalf("resolve: %v", err)
	}
	if _, err := repo.ExpireToolApproval(context.Background(), settled.ID); !errors.Is(err, ErrToolApprovalNotPending) {
		t.Errorf("expire after a decision = %v, want ErrToolApprovalNotPending", err)
	}
}

func TestConversationToolAllowanceIsIdempotentAndScoped(t *testing.T) {
	s, ids := seeded(t)
	conversations := NewConversationRepository(s)
	first, err := conversations.CreateConversation(context.Background(), ids["alice"])
	if err != nil {
		t.Fatalf("CreateConversation: %v", err)
	}
	second, err := conversations.CreateConversation(context.Background(), ids["alice"])
	if err != nil {
		t.Fatalf("CreateConversation: %v", err)
	}
	repo := NewToolApprovalRepository(s)

	if allowed, err := repo.ConversationAllowsTool(context.Background(), first.ID, "docs__lookup"); err != nil || allowed {
		t.Fatalf("fresh Conversation allows the tool = %v, %v; want false", allowed, err)
	}
	for i := 0; i < 2; i++ {
		if err := repo.AllowToolForConversation(context.Background(), first.ID, "docs__lookup"); err != nil {
			t.Fatalf("AllowToolForConversation #%d: %v", i+1, err)
		}
	}
	if allowed, err := repo.ConversationAllowsTool(context.Background(), first.ID, "docs__lookup"); err != nil || !allowed {
		t.Errorf("first Conversation allows the tool = %v, %v; want true", allowed, err)
	}
	if allowed, err := repo.ConversationAllowsTool(context.Background(), second.ID, "docs__lookup"); err != nil || allowed {
		t.Errorf("second Conversation allows the tool = %v, %v; want false", allowed, err)
	}
	if allowed, err := repo.ConversationAllowsTool(context.Background(), first.ID, "docs__search"); err != nil || allowed {
		t.Errorf("first Conversation allows another tool = %v, %v; want false", allowed, err)
	}
}
