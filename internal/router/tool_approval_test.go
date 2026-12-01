package router

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/phongnd2802/trelis/internal/application/service"
	apperrors "github.com/phongnd2802/trelis/internal/errors"
	"github.com/phongnd2802/trelis/internal/handler"
	"github.com/phongnd2802/trelis/internal/types"
	"github.com/phongnd2802/trelis/internal/types/interfaces"
)

// stubToolApprovals answers the Tool Approval routes for one owner and
// records what the handler asked.
type stubToolApprovals struct {
	owner       uuid.UUID
	approval    *types.ToolApproval
	getErr      error
	resolveErr  error
	getCalls    int
	resolveCall int
	gotID       uuid.UUID
	gotDecision types.ToolApprovalResolution
}

func (s *stubToolApprovals) caller(ctx context.Context) (types.Principal, bool) {
	principal, ok := types.PrincipalFromContext(ctx)
	return principal, ok && principal.ID == s.owner
}

func (s *stubToolApprovals) Get(ctx context.Context, id uuid.UUID) (*types.ToolApproval, error) {
	s.getCalls++
	s.gotID = id
	if _, mine := s.caller(ctx); !mine || s.approval == nil || id != s.approval.ID {
		return nil, apperrors.NewNotFoundError("Tool Approval not found")
	}
	return s.approval, s.getErr
}

func (s *stubToolApprovals) Resolve(ctx context.Context, id uuid.UUID,
	resolution types.ToolApprovalResolution,
) (*types.ToolApproval, error) {
	s.resolveCall++
	s.gotID = id
	s.gotDecision = resolution
	if _, mine := s.caller(ctx); !mine || s.approval == nil || id != s.approval.ID {
		return nil, apperrors.NewNotFoundError("Tool Approval not found")
	}
	if err := resolution.Validate(); err != nil {
		return nil, apperrors.NewValidationError(err.Error())
	}
	if s.resolveErr != nil {
		return nil, s.resolveErr
	}
	return s.approval, nil
}

var _ interfaces.ToolApprovalService = (*stubToolApprovals)(nil)

// newToolApprovalRouter is the router on one ToolApprovalService, with the
// other routes unmounted because these tests never call them.
func newToolApprovalRouter(approvals interfaces.ToolApprovalService) http.Handler {
	me := handler.NewPrincipalHandler(service.NewPrincipalService(nil, nil, nil))
	bob := types.Principal{ID: uuid.MustParse("0190d2a8-0000-7000-8000-000000000002"), Name: "bob"}
	return New(Readiness{}, keyring{"trelis_alice": alice, "trelis_bob": bob}, me,
		nil, nil, nil, nil, nil, nil, handler.NewToolApprovalHandler(approvals), nil, false)
}

// toolApproval is one pending approval owned by alice.
func toolApproval() *types.ToolApproval {
	conversationID := uuid.MustParse("0190d2a8-0000-7000-8000-0000000000c1")
	return &types.ToolApproval{
		ID:             uuid.MustParse("0190d2a8-0000-7000-8000-0000000000e1"),
		AnswerID:       uuid.MustParse("0190d2a8-0000-7000-8000-0000000000a1"),
		ConversationID: &conversationID,
		CallID:         "call_1",
		Tool:           "docs__lookup",
		Arguments:      json.RawMessage(`{"code":"ABCD"}`),
		Status:         types.ToolApprovalPending,
		Remember:       false,
		CreatedAt:      time.Date(2026, 11, 30, 9, 0, 0, 0, time.UTC),
		ExpiresAt:      time.Date(2026, 11, 30, 9, 2, 0, 0, time.UTC),
	}
}

func TestToolApprovalRoutesNeedAKey(t *testing.T) {
	h := newToolApprovalRouter(&stubToolApprovals{owner: alice.ID, approval: toolApproval()})
	path := "/tool-approvals/" + toolApproval().ID.String()
	for _, authorization := range []string{"", "Bearer wrong"} {
		if rec := get(t, h, path, authorization); rec.Code != http.StatusUnauthorized {
			t.Errorf("GET %s with %q = %d, want 401", path, authorization, rec.Code)
		}
		if rec := postJSON(t, h, path, `{"decision":"approve"}`, authorization); rec.Code != http.StatusUnauthorized {
			t.Errorf("POST %s with %q = %d, want 401", path, authorization, rec.Code)
		}
	}
}

func TestResolveToolApprovalAnswersTheStoredApproval(t *testing.T) {
	svc := &stubToolApprovals{owner: alice.ID, approval: toolApproval()}
	h := newToolApprovalRouter(svc)
	id := toolApproval().ID

	rec := postJSON(t, h, "/tool-approvals/"+id.String(),
		`{"decision":"approve","remember":true}`, "Bearer trelis_alice")
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /tool-approvals/%s = %d %s, want 200", id, rec.Code, rec.Body)
	}
	if svc.resolveCall != 1 || svc.gotID != id {
		t.Errorf("service called %d times for %s, want one for the route's id", svc.resolveCall, svc.gotID)
	}
	if svc.gotDecision.Decision != types.ToolApprovalDecisionApprove || !svc.gotDecision.Remember {
		t.Errorf("decision = %+v, want approve with remember", svc.gotDecision)
	}
	var got types.ToolApproval
	if err := json.Unmarshal(decode(t, rec).Data, &got); err != nil {
		t.Fatalf("data in %s is not a Tool Approval: %v", rec.Body, err)
	}
	if got.ID != id || got.AnswerID != toolApproval().AnswerID ||
		got.ConversationID == nil || *got.ConversationID != *toolApproval().ConversationID ||
		got.CallID != "call_1" || got.Tool != "docs__lookup" ||
		string(got.Arguments) != `{"code":"ABCD"}` || got.Status != types.ToolApprovalPending ||
		!got.ExpiresAt.Equal(toolApproval().ExpiresAt) {
		t.Errorf("approval = %+v, want the stored approval", got)
	}
	if strings.Contains(rec.Body.String(), `"principal_id"`) {
		t.Errorf("body = %s, want principal_id left out", rec.Body)
	}
	if !strings.Contains(rec.Body.String(), `"resolved_at":null`) {
		t.Errorf("body = %s, want resolved_at as null while pending", rec.Body)
	}
}

func TestGetToolApprovalAnswersTheStoredApproval(t *testing.T) {
	svc := &stubToolApprovals{owner: alice.ID, approval: toolApproval()}
	h := newToolApprovalRouter(svc)
	id := toolApproval().ID

	rec := get(t, h, "/tool-approvals/"+id.String(), "Bearer trelis_alice")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /tool-approvals/%s = %d %s, want 200", id, rec.Code, rec.Body)
	}
	if svc.getCalls != 1 || svc.gotID != id {
		t.Errorf("service called %d times for %s, want one for the route's id", svc.getCalls, svc.gotID)
	}
	var got types.ToolApproval
	if err := json.Unmarshal(decode(t, rec).Data, &got); err != nil {
		t.Fatalf("data in %s is not a Tool Approval: %v", rec.Body, err)
	}
	if got.ID != id || got.Tool != "docs__lookup" {
		t.Errorf("approval = %+v, want the stored approval", got)
	}
}

func TestAForeignToolApprovalIsTheSame404AsAnUnknownOrMalformedOne(t *testing.T) {
	h := newToolApprovalRouter(&stubToolApprovals{owner: alice.ID, approval: toolApproval()})
	unknown := uuid.New().String()

	foreign := get(t, h, "/tool-approvals/"+toolApproval().ID.String(), "Bearer trelis_bob")
	missing := get(t, h, "/tool-approvals/"+unknown, "Bearer trelis_alice")
	malformed := get(t, h, "/tool-approvals/not-a-uuid", "Bearer trelis_alice")
	for name, rec := range map[string]struct {
		code int
		body string
	}{
		"foreign":   {foreign.Code, foreign.Body.String()},
		"unknown":   {missing.Code, missing.Body.String()},
		"malformed": {malformed.Code, malformed.Body.String()},
	} {
		if rec.code != http.StatusNotFound {
			t.Errorf("%s GET = %d %s, want 404", name, rec.code, rec.body)
		}
	}
	if foreign.Body.String() != missing.Body.String() || foreign.Body.String() != malformed.Body.String() {
		t.Errorf("foreign %s, unknown %s, malformed %s; want the same body",
			foreign.Body, missing.Body, malformed.Body)
	}

	foreignResolve := postJSON(t, h, "/tool-approvals/"+toolApproval().ID.String(),
		`{"decision":"approve"}`, "Bearer trelis_bob")
	if foreignResolve.Code != http.StatusNotFound || foreignResolve.Body.String() != foreign.Body.String() {
		t.Errorf("foreign POST = %d %s, want the same 404 as GET", foreignResolve.Code, foreignResolve.Body)
	}
}

func TestResolvingASettledToolApprovalAnswers409(t *testing.T) {
	svc := &stubToolApprovals{
		owner:      alice.ID,
		approval:   toolApproval(),
		resolveErr: apperrors.NewConflictError("Tool Approval is no longer pending"),
	}
	h := newToolApprovalRouter(svc)

	rec := postJSON(t, h, "/tool-approvals/"+toolApproval().ID.String(),
		`{"decision":"reject"}`, "Bearer trelis_alice")
	if rec.Code != http.StatusConflict {
		t.Fatalf("POST /tool-approvals = %d %s, want 409", rec.Code, rec.Body)
	}
	if body := decode(t, rec).Error; body == nil || body.Code != int(apperrors.ErrConflict) {
		t.Errorf("error = %+v, want the conflict code", body)
	}
}

func TestResolveRejectsAMalformedBodyTravelingToTheService(t *testing.T) {
	svc := &stubToolApprovals{owner: alice.ID, approval: toolApproval()}
	h := newToolApprovalRouter(svc)
	path := "/tool-approvals/" + toolApproval().ID.String()

	for name, tc := range map[string]struct {
		body string
		code apperrors.ErrorCode
	}{
		"unknown field":     {body: `{"decision":"approve","remember_all":true}`, code: apperrors.ErrValidation},
		"wrong type":        {body: `{"decision":1}`, code: apperrors.ErrValidation},
		"invalid decision":  {body: `{"decision":"maybe"}`, code: apperrors.ErrValidation},
		"reject + remember": {body: `{"decision":"reject","remember":true}`, code: apperrors.ErrValidation},
		"not an object":     {body: `[]`, code: apperrors.ErrBadRequest},
		"two objects":       {body: `{}{}`, code: apperrors.ErrBadRequest},
	} {
		t.Run(name, func(t *testing.T) {
			rec := postJSON(t, h, path, tc.body, "Bearer trelis_alice")
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("POST %s = %d %s, want 400", tc.body, rec.Code, rec.Body)
			}
			if body := decode(t, rec).Error; body == nil || body.Code != int(tc.code) {
				t.Errorf("error = %+v, want code %d", body, tc.code)
			}
		})
	}
	if svc.resolveCall != 2 {
		t.Errorf("service called %d times, want only the two invalid decisions", svc.resolveCall)
	}
}
