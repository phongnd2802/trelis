package service

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"

	"github.com/phongnd2802/trelis/internal/application/repository"
	"github.com/phongnd2802/trelis/internal/db"
	"github.com/phongnd2802/trelis/internal/db/dbtest"
	"github.com/phongnd2802/trelis/internal/db/sqlc"
	apperrors "github.com/phongnd2802/trelis/internal/errors"
	"github.com/phongnd2802/trelis/internal/logger"
	"github.com/phongnd2802/trelis/internal/types"
	"github.com/phongnd2802/trelis/internal/types/interfaces"
)

// approvalFixture is one migrated database with alice, bob and one of Alice's
// Conversations, plus the Tool Approval service on it.
type approvalFixture struct {
	approvals    interfaces.ToolApprovalManager
	store        db.Store
	alice, bob   uuid.UUID
	conversation uuid.UUID
}

func newApprovalFixture(t *testing.T, timeout time.Duration) *approvalFixture {
	t.Helper()
	store := db.NewStore(dbtest.Migrated(t))
	ctx := context.Background()
	relations := store.Querier(ctx)
	alice, err := relations.CreatePrincipal(ctx, sqlc.CreatePrincipalParams{Name: "alice"})
	if err != nil {
		t.Fatalf("create alice: %v", err)
	}
	bob, err := relations.CreatePrincipal(ctx, sqlc.CreatePrincipalParams{Name: "bob"})
	if err != nil {
		t.Fatalf("create bob: %v", err)
	}
	conversation, err := repository.NewConversationRepository(store).CreateConversation(ctx, alice.ID)
	if err != nil {
		t.Fatalf("create conversation: %v", err)
	}
	return &approvalFixture{
		approvals:    NewToolApprovalService(store, repository.NewToolApprovalRepository(store), timeout),
		store:        store,
		alice:        alice.ID,
		bob:          bob.ID,
		conversation: conversation.ID,
	}
}

// request asks the gate for one approval of the test tool.
func (f *approvalFixture) request(t *testing.T, gate interfaces.ToolApprovalGate,
	callID string,
) *types.ToolApproval {
	t.Helper()
	approval, err := gate.Request(context.Background(), types.ToolApprovalRequest{
		CallID:    callID,
		Tool:      "docs__lookup",
		Arguments: json.RawMessage(`{"code":"ABCD"}`),
	})
	if err != nil {
		t.Fatalf("Request: %v", err)
	}
	if approval == nil {
		t.Fatal("Request = nil, want a pending approval")
	}
	return approval
}

// waitResult is what one gate Wait returned.
type waitResult struct {
	status types.ToolApprovalStatus
	err    error
}

// waitInBackground waits in a goroutine, so the test can resolve the approval
// while it is blocked.
func waitInBackground(gate interfaces.ToolApprovalGate, id uuid.UUID) <-chan waitResult {
	results := make(chan waitResult, 1)
	go func() {
		status, err := gate.Wait(context.Background(), id)
		results <- waitResult{status: status, err: err}
	}()
	return results
}

// awaitWait fails when Wait does not return within a few seconds.
func awaitWait(t *testing.T, results <-chan waitResult) types.ToolApprovalStatus {
	t.Helper()
	select {
	case got := <-results:
		if got.err != nil {
			t.Fatalf("Wait: %v", got.err)
		}
		return got.status
	case <-time.After(5 * time.Second):
		t.Fatal("Wait did not return within 5s")
		return ""
	}
}

func (f *approvalFixture) resolve(t *testing.T, principalID, id uuid.UUID,
	resolution types.ToolApprovalResolution,
) (*types.ToolApproval, error) {
	t.Helper()
	return f.approvals.Resolve(callerContext(principalID), id, resolution)
}

func TestTheToolApprovalGateWaitsForAnApproval(t *testing.T) {
	f := newApprovalFixture(t, time.Minute)
	gate := f.approvals.Gate(f.alice, uuid.New(), &f.conversation)
	approval := f.request(t, gate, "call_1")

	status := waitInBackground(gate, approval.ID)
	resolved, err := f.resolve(t, f.alice, approval.ID,
		types.ToolApprovalResolution{Decision: types.ToolApprovalDecisionApprove})
	if err != nil {
		t.Fatalf("Resolve approve: %v", err)
	}
	if resolved.Status != types.ToolApprovalApproved || resolved.ResolvedAt == nil {
		t.Errorf("resolved = %+v, want approved with resolved_at", resolved)
	}
	if got := awaitWait(t, status); got != types.ToolApprovalApproved {
		t.Errorf("Wait = %q, want approved", got)
	}
}

func TestTheToolApprovalGateReportsARejection(t *testing.T) {
	f := newApprovalFixture(t, time.Minute)
	gate := f.approvals.Gate(f.alice, uuid.New(), nil)
	approval := f.request(t, gate, "call_1")

	status := waitInBackground(gate, approval.ID)
	if _, err := f.resolve(t, f.alice, approval.ID,
		types.ToolApprovalResolution{Decision: types.ToolApprovalDecisionReject}); err != nil {
		t.Fatalf("Resolve reject: %v", err)
	}
	if got := awaitWait(t, status); got != types.ToolApprovalRejected {
		t.Errorf("Wait = %q, want rejected", got)
	}
}

func TestTheToolApprovalWaitExpiresAndIsWrittenBack(t *testing.T) {
	f := newApprovalFixture(t, 100*time.Millisecond)
	gate := f.approvals.Gate(f.alice, uuid.New(), nil)
	approval := f.request(t, gate, "call_1")

	if got := awaitWait(t, waitInBackground(gate, approval.ID)); got != types.ToolApprovalExpired {
		t.Fatalf("Wait = %q, want expired", got)
	}
	stored, err := f.approvals.Get(callerContext(f.alice), approval.ID)
	if err != nil {
		t.Fatalf("Get after expiry: %v", err)
	}
	if stored.Status != types.ToolApprovalExpired || stored.ResolvedAt == nil {
		t.Errorf("stored = %+v, want expired with resolved_at", stored)
	}
	if _, err := f.resolve(t, f.alice, approval.ID,
		types.ToolApprovalResolution{Decision: types.ToolApprovalDecisionApprove}); !isAppError(err, apperrors.ErrConflict, 409) {
		t.Errorf("resolve an expired approval = %v, want the 409 conflict", err)
	}
}

func TestAWaitStartedAfterTheDecisionReturnsItWithoutBlocking(t *testing.T) {
	f := newApprovalFixture(t, time.Hour)
	gate := f.approvals.Gate(f.alice, uuid.New(), nil)
	approval := f.request(t, gate, "call_1")

	if _, err := f.resolve(t, f.alice, approval.ID,
		types.ToolApprovalResolution{Decision: types.ToolApprovalDecisionApprove}); err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if got := awaitWait(t, waitInBackground(gate, approval.ID)); got != types.ToolApprovalApproved {
		t.Errorf("Wait = %q, want the decision that already committed", got)
	}
}

func TestAnExpiryThatLosesTheRaceUsesTheDecision(t *testing.T) {
	f := newApprovalFixture(t, time.Minute)
	gate := f.approvals.Gate(f.alice, uuid.New(), nil)
	approval := f.request(t, gate, "call_1")
	if _, err := f.resolve(t, f.alice, approval.ID,
		types.ToolApprovalResolution{Decision: types.ToolApprovalDecisionReject}); err != nil {
		t.Fatalf("Resolve: %v", err)
	}

	// The timeout path runs after the decision committed: its guarded update
	// matches nothing, and the stored decision is what the call uses.
	status, expired, err := gate.(*toolApprovalGate).expire(context.Background(), approval.ID)
	if err != nil {
		t.Fatalf("expire after a decision: %v", err)
	}
	if status != types.ToolApprovalRejected || expired {
		t.Errorf("expire after a decision = %q, expired %v; want the stored rejection", status, expired)
	}
}

func TestACancelledWaitExpiresTheApproval(t *testing.T) {
	f := newApprovalFixture(t, time.Hour)
	gate := f.approvals.Gate(f.alice, uuid.New(), nil)
	approval := f.request(t, gate, "call_1")

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	got, err := gate.Wait(ctx, approval.ID)
	if err != nil {
		t.Fatalf("Wait on a cancelled context: %v", err)
	}
	if got != types.ToolApprovalExpired {
		t.Errorf("Wait = %q, want expired", got)
	}
	stored, err := f.approvals.Get(callerContext(f.alice), approval.ID)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if stored.Status != types.ToolApprovalExpired {
		t.Errorf("stored status = %q, want expired", stored.Status)
	}
}

func TestRememberSkipsTheNextApprovalInTheSameConversationOnly(t *testing.T) {
	f := newApprovalFixture(t, time.Minute)
	gate := f.approvals.Gate(f.alice, uuid.New(), &f.conversation)
	approval := f.request(t, gate, "call_1")

	status := waitInBackground(gate, approval.ID)
	if _, err := f.resolve(t, f.alice, approval.ID, types.ToolApprovalResolution{
		Decision: types.ToolApprovalDecisionApprove,
		Remember: true,
	}); err != nil {
		t.Fatalf("Resolve approve with remember: %v", err)
	}
	if got := awaitWait(t, status); got != types.ToolApprovalApproved {
		t.Fatalf("Wait = %q, want approved", got)
	}

	next, err := gate.Request(context.Background(), types.ToolApprovalRequest{
		CallID: "call_2", Tool: "docs__lookup", Arguments: json.RawMessage(`{}`),
	})
	if err != nil {
		t.Fatalf("Request after remember: %v", err)
	}
	if next != nil {
		t.Errorf("Request after remember = %+v, want nil so the call runs at once", next)
	}

	otherConversation := f.createConversation(t)
	elsewhere := f.approvals.Gate(f.alice, uuid.New(), &otherConversation)
	if approval := f.request(t, elsewhere, "call_3"); approval == nil {
		t.Fatal("another Conversation asked for no approval, want its own")
	}

	otherTool := f.approvals.Gate(f.alice, uuid.New(), &f.conversation)
	request, err := otherTool.Request(context.Background(), types.ToolApprovalRequest{
		CallID: "call_4", Tool: "docs__search", Arguments: json.RawMessage(`{}`),
	})
	if err != nil {
		t.Fatalf("Request for another tool: %v", err)
	}
	if request == nil {
		t.Error("another tool asked for no approval, want its own")
	}
}

func (f *approvalFixture) createConversation(t *testing.T) uuid.UUID {
	t.Helper()
	conversation, err := repository.NewConversationRepository(f.store).CreateConversation(
		context.Background(), f.alice)
	if err != nil {
		t.Fatalf("create conversation: %v", err)
	}
	return conversation.ID
}

func TestOnlyTheAskingPrincipalCanResolveOrReadAnApproval(t *testing.T) {
	f := newApprovalFixture(t, time.Minute)
	gate := f.approvals.Gate(f.alice, uuid.New(), nil)
	approval := f.request(t, gate, "call_1")

	_, getErr := f.approvals.Get(callerContext(f.bob), approval.ID)
	_, unknownErr := f.approvals.Get(callerContext(f.bob), uuid.New())
	if !isAppError(getErr, apperrors.ErrNotFound, 404) || !isAppError(unknownErr, apperrors.ErrNotFound, 404) {
		t.Fatalf("foreign Get = %v, unknown Get = %v; want the same 404", getErr, unknownErr)
	}
	if !sameAppMessage(t, getErr, unknownErr) {
		t.Error("a foreign approval and an unknown one answer different bodies")
	}
	if _, err := f.resolve(t, f.bob, approval.ID,
		types.ToolApprovalResolution{Decision: types.ToolApprovalDecisionApprove}); !isAppError(err, apperrors.ErrNotFound, 404) {
		t.Errorf("foreign Resolve = %v, want 404", err)
	}
	stored, err := f.approvals.Get(callerContext(f.alice), approval.ID)
	if err != nil {
		t.Fatalf("Get as the owner: %v", err)
	}
	if stored.Status != types.ToolApprovalPending {
		t.Errorf("status after a foreign decision = %q, want still pending", stored.Status)
	}
}

func TestAResolvedApprovalCannotBeResolvedAgain(t *testing.T) {
	f := newApprovalFixture(t, time.Minute)
	gate := f.approvals.Gate(f.alice, uuid.New(), nil)
	approval := f.request(t, gate, "call_1")
	if _, err := f.resolve(t, f.alice, approval.ID,
		types.ToolApprovalResolution{Decision: types.ToolApprovalDecisionApprove}); err != nil {
		t.Fatalf("Resolve approve: %v", err)
	}

	_, err := f.resolve(t, f.alice, approval.ID,
		types.ToolApprovalResolution{Decision: types.ToolApprovalDecisionReject})
	if !isAppError(err, apperrors.ErrConflict, 409) {
		t.Errorf("second Resolve = %v, want the 409 conflict", err)
	}
}

func TestRejectWithRememberIsRejected(t *testing.T) {
	f := newApprovalFixture(t, time.Minute)
	gate := f.approvals.Gate(f.alice, uuid.New(), &f.conversation)
	approval := f.request(t, gate, "call_1")

	_, err := f.resolve(t, f.alice, approval.ID, types.ToolApprovalResolution{
		Decision: types.ToolApprovalDecisionReject,
		Remember: true,
	})
	if !isAppError(err, apperrors.ErrValidation, 400) ||
		!strings.Contains(err.Error(), "remember applies only to approve") {
		t.Fatalf("reject with remember = %v, want the 400 naming where remember applies", err)
	}
	stored, err := f.approvals.Get(callerContext(f.alice), approval.ID)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if stored.Status != types.ToolApprovalPending {
		t.Errorf("status = %q, want the approval left pending", stored.Status)
	}
}

func TestRememberNeedsAConversation(t *testing.T) {
	f := newApprovalFixture(t, time.Minute)
	gate := f.approvals.Gate(f.alice, uuid.New(), nil)
	approval := f.request(t, gate, "call_1")

	_, err := f.resolve(t, f.alice, approval.ID, types.ToolApprovalResolution{
		Decision: types.ToolApprovalDecisionApprove,
		Remember: true,
	})
	if !isAppError(err, apperrors.ErrValidation, 400) {
		t.Fatalf("remember without a Conversation = %v, want 400", err)
	}
	stored, err := f.approvals.Get(callerContext(f.alice), approval.ID)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if stored.Status != types.ToolApprovalPending {
		t.Errorf("status = %q, want the approval left pending", stored.Status)
	}
}

func TestAnInvalidDecisionIsRejectedBeforeTheApprovalChanges(t *testing.T) {
	f := newApprovalFixture(t, time.Minute)
	gate := f.approvals.Gate(f.alice, uuid.New(), nil)
	approval := f.request(t, gate, "call_1")

	_, err := f.resolve(t, f.alice, approval.ID, types.ToolApprovalResolution{Decision: "maybe"})
	if !isAppError(err, apperrors.ErrValidation, 400) {
		t.Fatalf("invalid decision = %v, want 400", err)
	}
	stored, err := f.approvals.Get(callerContext(f.alice), approval.ID)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if stored.Status != types.ToolApprovalPending {
		t.Errorf("status = %q, want the approval left pending", stored.Status)
	}
}

func TestTheToolApprovalServiceNeedsACaller(t *testing.T) {
	f := newApprovalFixture(t, time.Minute)
	if _, err := f.approvals.Get(context.Background(), uuid.New()); err == nil {
		t.Error("Get without a Principal = nil, want an error")
	}
	if _, err := f.approvals.Resolve(context.Background(), uuid.New(),
		types.ToolApprovalResolution{Decision: types.ToolApprovalDecisionApprove}); err == nil {
		t.Error("Resolve without a Principal = nil, want an error")
	}
}

func TestResolvingAnApprovalLogsIDsButNotTheArguments(t *testing.T) {
	const secret = "bí-mật-ABCD"
	f := newApprovalFixture(t, time.Minute)
	core, logs := observer.New(zapcore.DebugLevel)
	ctx := logger.WithContext(callerContext(f.alice), zap.New(core))
	gate := f.approvals.Gate(f.alice, uuid.New(), nil)
	approval, err := gate.Request(ctx, types.ToolApprovalRequest{
		CallID: "call_1", Tool: "docs__lookup", Arguments: json.RawMessage(`{"code":"` + secret + `"}`),
	})
	if err != nil {
		t.Fatalf("Request: %v", err)
	}
	if _, err := f.approvals.Resolve(ctx, approval.ID,
		types.ToolApprovalResolution{Decision: types.ToolApprovalDecisionApprove}); err != nil {
		t.Fatalf("Resolve: %v", err)
	}

	entries := logs.FilterMessage("tool approval resolved").All()
	if len(entries) != 1 {
		t.Fatalf("logged %d resolutions, want one: %v", len(entries), logs.All())
	}
	fields := entries[0].ContextMap()
	if fields["tool"] != "docs__lookup" || fields["status"] != "approved" || fields["approval"] == nil {
		t.Errorf("resolution fields = %v, want the approval, tool and status", fields)
	}
	for _, entry := range logs.All() {
		if strings.Contains(entry.Message, secret) {
			t.Errorf("log message %q carries the arguments", entry.Message)
		}
		for name, value := range entry.ContextMap() {
			if text := fmt.Sprint(value); strings.Contains(text, secret) {
				t.Errorf("log field %q = %q carries the arguments", name, text)
			}
		}
	}
}

// isAppError reports whether err is the AppError with code and HTTPCode.
func isAppError(err error, code apperrors.ErrorCode, httpCode int) bool {
	appErr, ok := apperrors.IsAppError(err)
	return ok && appErr.Code == code && appErr.HTTPCode == httpCode
}

// sameAppMessage reports whether two errors are AppErrors with the same
// message.
func sameAppMessage(t *testing.T, a, b error) bool {
	t.Helper()
	first, ok := apperrors.IsAppError(a)
	if !ok {
		return false
	}
	second, ok := apperrors.IsAppError(b)
	return ok && strings.EqualFold(first.Message, second.Message)
}
