package service_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"

	"github.com/phongnd2802/trelis/internal/application/repository"
	"github.com/phongnd2802/trelis/internal/application/service"
	"github.com/phongnd2802/trelis/internal/db"
	"github.com/phongnd2802/trelis/internal/db/dbtest"
	werrors "github.com/phongnd2802/trelis/internal/errors"
	"github.com/phongnd2802/trelis/internal/logger"
	"github.com/phongnd2802/trelis/internal/types"
	"github.com/phongnd2802/trelis/internal/types/interfaces"
)

// observedContext is a context whose logs a test can read.
func observedContext() (context.Context, *observer.ObservedLogs) {
	core, logs := observer.New(zapcore.DebugLevel)
	return logger.WithContext(context.Background(), zap.New(core)), logs
}

// services is the Principal and Auth services on one database, so a test can
// issue a key and then authenticate with it.
type services struct {
	interfaces.PrincipalService
	interfaces.AuthService
}

func newServicesOn(pool *pgxpool.Pool) services {
	store := db.NewStore(pool)
	principals, keys := repository.NewPrincipalRepository(store), repository.NewAPIKeyRepository(store)
	return services{
		PrincipalService: service.NewPrincipalService(store, principals, keys),
		AuthService:      service.NewAuthService(principals, keys),
	}
}

func newServices(t *testing.T) services {
	t.Helper()
	return newServicesOn(dbtest.Migrated(t))
}

func TestAKeyAuthenticatesAsItsPrincipal(t *testing.T) {
	s := newServices(t)
	ctx := context.Background()
	alice, err := s.CreatePrincipal(ctx, "alice", false)
	if err != nil {
		t.Fatalf("CreatePrincipal: %v", err)
	}
	_, key, err := s.CreateAPIKey(ctx, "alice")
	if err != nil {
		t.Fatalf("CreateKey: %v", err)
	}

	got, err := s.Authenticate(ctx, key)
	if err != nil {
		t.Fatalf("Authenticate: %v", err)
	}
	if got.ID != alice.ID || got.Name != "alice" {
		t.Fatalf("Authenticate = %+v, want alice (%s)", got, alice.ID)
	}
}

func TestAnUnknownKeyIsUnauthenticated(t *testing.T) {
	s := newServices(t)
	ctx := context.Background()
	if _, err := s.CreatePrincipal(ctx, "alice", false); err != nil {
		t.Fatal(err)
	}
	_, key, err := s.CreateAPIKey(ctx, "alice")
	if err != nil {
		t.Fatal(err)
	}

	for _, bad := range []string{"", "trelis_nope", key + "x"} {
		if _, err := s.Authenticate(ctx, bad); !errors.Is(err, interfaces.ErrUnauthenticated) {
			t.Errorf("Authenticate(%q) err = %v, want ErrUnauthenticated", bad, err)
		}
	}
}

func TestAuthenticateReturnsThePrincipalsGroups(t *testing.T) {
	s := newServices(t)
	ctx := context.Background()
	for _, name := range []string{"alice", "bob"} {
		if _, err := s.CreatePrincipal(ctx, name, false); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"tax", "legal", "hr"} {
		if _, err := s.CreateGroup(ctx, name); err != nil {
			t.Fatalf("CreateGroup(%s): %v", name, err)
		}
	}
	for _, m := range [][2]string{{"tax", "alice"}, {"legal", "alice"}, {"hr", "bob"}, {"tax", "alice"}} {
		if err := s.AddMember(ctx, m[0], m[1]); err != nil {
			t.Fatalf("AddMember(%s, %s): %v", m[0], m[1], err)
		}
	}

	_, aliceKey, err := s.CreateAPIKey(ctx, "alice")
	if err != nil {
		t.Fatal(err)
	}
	alice, err := s.Authenticate(ctx, aliceKey)
	if err != nil {
		t.Fatal(err)
	}
	if got := groupNames(alice); !slices.Equal(got, []string{"legal", "tax"}) {
		t.Errorf("alice's groups = %v, want [legal tax]", got)
	}
}

func TestAPrincipalWithNoGroupsHasAnEmptyList(t *testing.T) {
	s := newServices(t)
	ctx := context.Background()
	if _, err := s.CreatePrincipal(ctx, "carol", false); err != nil {
		t.Fatal(err)
	}
	_, key, err := s.CreateAPIKey(ctx, "carol")
	if err != nil {
		t.Fatal(err)
	}
	carol, err := s.Authenticate(ctx, key)
	if err != nil {
		t.Fatal(err)
	}
	if carol.Groups == nil || len(carol.Groups) != 0 {
		t.Errorf("carol.Groups = %#v, want an empty, non-nil list", carol.Groups)
	}
}

func TestAddAndRemoveMemberRejectUnknownNames(t *testing.T) {
	s := newServices(t)
	ctx := context.Background()
	if _, err := s.CreatePrincipal(ctx, "alice", false); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateGroup(ctx, "tax"); err != nil {
		t.Fatal(err)
	}
	for _, op := range []struct {
		name string
		call func() error
	}{
		{"AddMember", func() error { return s.AddMember(ctx, "nope", "alice") }},
		{"RemoveMember", func() error { return s.RemoveMember(ctx, "nope", "alice") }},
	} {
		if err := op.call(); !errors.Is(err, repository.ErrGroupNotFound) {
			t.Errorf("%s with an unknown group: err = %v, want ErrGroupNotFound", op.name, err)
		}
	}
	for _, op := range []struct {
		name string
		call func() error
	}{
		{"AddMember", func() error { return s.AddMember(ctx, "tax", "nope") }},
		{"RemoveMember", func() error { return s.RemoveMember(ctx, "tax", "nope") }},
	} {
		if err := op.call(); !errors.Is(err, repository.ErrPrincipalNotFound) {
			t.Errorf("%s with an unknown principal: err = %v, want ErrPrincipalNotFound", op.name, err)
		}
	}
	if _, _, err := s.CreateAPIKey(ctx, "nope"); !errors.Is(err, repository.ErrPrincipalNotFound) {
		t.Errorf("key for unknown principal: err = %v, want ErrPrincipalNotFound", err)
	}
}

func TestOnlyAnOperatorChangesGroupMembership(t *testing.T) {
	s := newServices(t)
	ctx := context.Background()
	operator, err := s.CreatePrincipal(ctx, "root", true)
	if err != nil {
		t.Fatal(err)
	}
	alice, err := s.CreatePrincipal(ctx, "alice", false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateGroup(ctx, "tax"); err != nil {
		t.Fatal(err)
	}
	_, aliceKey, err := s.CreateAPIKey(ctx, "alice")
	if err != nil {
		t.Fatal(err)
	}
	operatorCtx := types.WithPrincipal(ctx, operator)
	aliceCtx := types.WithPrincipal(ctx, alice)

	if err := s.EnsureOperator(operatorCtx); err != nil {
		t.Errorf("EnsureOperator(operator) = %v, want nil", err)
	}
	if err := s.EnsureOperator(aliceCtx); !isForbidden(err) {
		t.Errorf("EnsureOperator(non-operator) = %v, want 403", err)
	}

	// A non-operator learns nothing about which Groups exist: the 403 comes
	// before either name is looked up.
	err = s.AddGroupMember(aliceCtx, "nope", "ghost")
	appErr, ok := werrors.IsAppError(err)
	if !ok || appErr.Code != werrors.ErrForbidden || appErr.HTTPCode != 403 {
		t.Errorf("non-operator AddGroupMember = %v, want 403", err)
	}
	err = s.RemoveGroupMember(aliceCtx, "nope", "ghost")
	appErr, ok = werrors.IsAppError(err)
	if !ok || appErr.Code != werrors.ErrForbidden || appErr.HTTPCode != 403 {
		t.Errorf("non-operator RemoveGroupMember = %v, want 403", err)
	}

	// For an operator, an unknown name is a 404 naming which one.
	for _, tc := range []struct {
		call func() error
		name string
	}{
		{func() error { return s.AddGroupMember(operatorCtx, "nope", "alice") }, "nope"},
		{func() error { return s.AddGroupMember(operatorCtx, "tax", "ghost") }, "ghost"},
		{func() error { return s.RemoveGroupMember(operatorCtx, "nope", "alice") }, "nope"},
		{func() error { return s.RemoveGroupMember(operatorCtx, "tax", "ghost") }, "ghost"},
	} {
		err := tc.call()
		appErr, ok := werrors.IsAppError(err)
		if !ok || appErr.Code != werrors.ErrNotFound || appErr.HTTPCode != 404 {
			t.Errorf("operator membership call = %v, want 404", err)
			continue
		}
		if !strings.Contains(appErr.Message, tc.name) {
			t.Errorf("404 message = %q, want it to name %q", appErr.Message, tc.name)
		}
	}

	if err := s.AddGroupMember(operatorCtx, "tax", "alice"); err != nil {
		t.Fatalf("operator AddGroupMember: %v", err)
	}
	if err := s.AddGroupMember(operatorCtx, "tax", "alice"); err != nil {
		t.Errorf("adding the same member again = %v, want a no-op", err)
	}
	if p, err := s.Authenticate(ctx, aliceKey); err != nil || !slices.Equal(groupNames(p), []string{"tax"}) {
		t.Errorf("alice after the add = %+v, %v; want tax", p, err)
	}
	if err := s.RemoveGroupMember(operatorCtx, "tax", "alice"); err != nil {
		t.Fatalf("operator RemoveGroupMember: %v", err)
	}
	if err := s.RemoveGroupMember(operatorCtx, "tax", "alice"); err != nil {
		t.Errorf("removing an absent member = %v, want a no-op", err)
	}
	if p, err := s.Authenticate(ctx, aliceKey); err != nil || len(p.Groups) != 0 {
		t.Errorf("alice after the remove = %+v, %v; want no Groups", p, err)
	}
}

// isForbidden reports whether err is the HTTP API's 403.
func isForbidden(err error) bool {
	appErr, ok := werrors.IsAppError(err)
	return ok && appErr.Code == werrors.ErrForbidden && appErr.HTTPCode == 403
}

func TestMembershipChangesLogIDsWithoutNames(t *testing.T) {
	ctx, logs := observedContext()
	s := newServices(t)
	operator, err := s.CreatePrincipal(ctx, "root", true)
	if err != nil {
		t.Fatal(err)
	}
	alice, err := s.CreatePrincipal(ctx, "alice", false)
	if err != nil {
		t.Fatal(err)
	}
	group, err := s.CreateGroup(ctx, "tax")
	if err != nil {
		t.Fatal(err)
	}
	operatorCtx := types.WithPrincipal(ctx, operator)

	if err := s.AddGroupMember(operatorCtx, "tax", "alice"); err != nil {
		t.Fatalf("AddGroupMember: %v", err)
	}
	assertMembershipLog(t, logs, "group member added", group.ID, alice.ID, operator.ID)
	if err := s.RemoveGroupMember(operatorCtx, "tax", "alice"); err != nil {
		t.Fatalf("RemoveGroupMember: %v", err)
	}
	assertMembershipLog(t, logs, "group member removed", group.ID, alice.ID, operator.ID)
}

// assertMembershipLog checks one membership log line and that it names no
// Principal, Group or Document.
func assertMembershipLog(t *testing.T, logs *observer.ObservedLogs, message string,
	groupID, principalID, operatorID uuid.UUID,
) {
	t.Helper()
	entries := logs.FilterMessage(message).All()
	if len(entries) != 1 {
		t.Fatalf("logger saw %d %q lines, want 1", len(entries), message)
	}
	entry := entries[0]
	fields := entry.ContextMap()
	want := map[string]any{
		"group":     groupID.String(),
		"principal": principalID.String(),
		"operator":  operatorID.String(),
	}
	for k, v := range want {
		if fields[k] != v {
			t.Errorf("%s = %v, want %v", k, fields[k], v)
		}
	}
	record := fmt.Sprintf("%s %v", entry.Message, fields)
	for _, name := range []string{"root", "alice", "tax"} {
		if strings.Contains(record, name) {
			t.Errorf("the log record names %q: %s", name, record)
		}
	}
}

func TestSetOperatorChangesWhatTheKeyAuthenticatesAs(t *testing.T) {
	s := newServices(t)
	ctx := context.Background()
	if _, err := s.CreatePrincipal(ctx, "alice", false); err != nil {
		t.Fatal(err)
	}
	_, key, err := s.CreateAPIKey(ctx, "alice")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetOperator(ctx, "alice", true); err != nil {
		t.Fatalf("SetOperator(on): %v", err)
	}
	p, err := s.Authenticate(ctx, key)
	if err != nil || !p.Operator {
		t.Errorf("Authenticate after SetOperator(on) = %+v, %v; want operator true", p, err)
	}
	if err := s.SetOperator(ctx, "alice", false); err != nil {
		t.Fatalf("SetOperator(off): %v", err)
	}
	if p, err = s.Authenticate(ctx, key); err != nil || p.Operator {
		t.Errorf("Authenticate after SetOperator(off) = %+v, %v; want operator false", p, err)
	}
	if err := s.SetOperator(ctx, "ghost", true); !errors.Is(err, repository.ErrPrincipalNotFound) {
		t.Errorf("SetOperator(ghost) = %v, want ErrPrincipalNotFound", err)
	}
}

func groupNames(p types.Principal) []string {
	names := make([]string, 0, len(p.Groups))
	for _, g := range p.Groups {
		names = append(names, g.Name)
	}
	return names
}

func TestKeysAreStoredHashed(t *testing.T) {
	pool := dbtest.Migrated(t)
	s := newServicesOn(pool)
	ctx := context.Background()
	if _, err := s.CreatePrincipal(ctx, "alice", false); err != nil {
		t.Fatal(err)
	}
	_, key, err := s.CreateAPIKey(ctx, "alice")
	if err != nil {
		t.Fatal(err)
	}

	// The acceptance criterion is about what sits in the table, so read it directly.
	var rows int
	var leaked bool
	err = pool.QueryRow(ctx, `
		SELECT count(*),
		       coalesce(bool_or(row_to_json(k)::text LIKE '%' || $1 || '%'
		                        OR position(convert_to($1, 'UTF8') IN k.key_hash) > 0), false)
		FROM api_keys k`, key).Scan(&rows, &leaked)
	if err != nil {
		t.Fatal(err)
	}
	if rows != 1 || leaked {
		t.Fatalf("api_keys has %d rows, plaintext key present = %v; want 1 row and no plaintext", rows, leaked)
	}
}

func TestNamesAreUnique(t *testing.T) {
	s := newServices(t)
	ctx := context.Background()
	if _, err := s.CreatePrincipal(ctx, "alice", false); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreatePrincipal(ctx, "alice", false); !errors.Is(err, repository.ErrPrincipalExists) {
		t.Errorf("second principal alice: err = %v, want ErrPrincipalExists", err)
	}
	if _, err := s.CreateGroup(ctx, "tax"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateGroup(ctx, "tax"); !errors.Is(err, repository.ErrGroupExists) {
		t.Errorf("second group tax: err = %v, want ErrGroupExists", err)
	}
}

func TestARevokedKeyNoLongerAuthenticates(t *testing.T) {
	s := newServices(t)
	ctx := context.Background()
	if _, err := s.CreatePrincipal(ctx, "alice", false); err != nil {
		t.Fatal(err)
	}
	leaked, leakedKey, err := s.CreateAPIKey(ctx, "alice")
	if err != nil {
		t.Fatal(err)
	}
	_, otherKey, err := s.CreateAPIKey(ctx, "alice")
	if err != nil {
		t.Fatal(err)
	}

	if err := s.RevokeAPIKey(ctx, leaked.ID); err != nil {
		t.Fatalf("RevokeKey: %v", err)
	}
	if _, err := s.Authenticate(ctx, leakedKey); !errors.Is(err, interfaces.ErrUnauthenticated) {
		t.Errorf("revoked key: err = %v, want ErrUnauthenticated", err)
	}
	if p, err := s.Authenticate(ctx, otherKey); err != nil || p.Name != "alice" {
		t.Errorf("alice's other key = (%+v, %v), want it to still authenticate", p, err)
	}
}

func TestListKeysShowsEachKeyAndWhetherItIsRevoked(t *testing.T) {
	s := newServices(t)
	ctx := context.Background()
	for _, name := range []string{"alice", "bob"} {
		if _, err := s.CreatePrincipal(ctx, name, false); err != nil {
			t.Fatal(err)
		}
	}
	first, _, err := s.CreateAPIKey(ctx, "alice")
	if err != nil {
		t.Fatal(err)
	}
	second, _, err := s.CreateAPIKey(ctx, "alice")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.CreateAPIKey(ctx, "bob"); err != nil {
		t.Fatal(err)
	}
	if err := s.RevokeAPIKey(ctx, first.ID); err != nil {
		t.Fatal(err)
	}

	keys, err := s.ListAPIKeys(ctx, "alice")
	if err != nil {
		t.Fatalf("ListKeys: %v", err)
	}
	if len(keys) != 2 || keys[0].ID != first.ID || keys[1].ID != second.ID {
		t.Fatalf("ListKeys(alice) = %+v, want alice's two keys, oldest first", keys)
	}
	if keys[0].RevokedAt == nil || keys[1].RevokedAt != nil {
		t.Errorf("revoked = [%v %v], want [revoked, active]", keys[0].RevokedAt, keys[1].RevokedAt)
	}
	if keys[1].CreatedAt.IsZero() || !keys[1].CreatedAt.Equal(second.CreatedAt) {
		t.Errorf("CreatedAt = %v, want %v from CreateKey", keys[1].CreatedAt, second.CreatedAt)
	}

	if _, err := s.ListAPIKeys(ctx, "ghost"); !errors.Is(err, repository.ErrPrincipalNotFound) {
		t.Errorf("ListAPIKeys(ghost) err = %v, want ErrPrincipalNotFound", err)
	}
}

func TestRevokingTwiceKeepsTheFirstRevocation(t *testing.T) {
	s := newServices(t)
	ctx := context.Background()
	if _, err := s.CreatePrincipal(ctx, "alice", false); err != nil {
		t.Fatal(err)
	}
	k, _, err := s.CreateAPIKey(ctx, "alice")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.RevokeAPIKey(ctx, k.ID); err != nil {
		t.Fatal(err)
	}
	before, err := s.ListAPIKeys(ctx, "alice")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.RevokeAPIKey(ctx, k.ID); err != nil {
		t.Fatalf("second RevokeKey: %v, want a no-op", err)
	}
	after, err := s.ListAPIKeys(ctx, "alice")
	if err != nil {
		t.Fatal(err)
	}
	if !after[0].RevokedAt.Equal(*before[0].RevokedAt) {
		t.Errorf("RevokedAt moved from %v to %v", before[0].RevokedAt, after[0].RevokedAt)
	}
}

func TestRevokingAnUnknownKeyIsNotFound(t *testing.T) {
	s := newServices(t)
	if err := s.RevokeAPIKey(context.Background(), uuid.New()); !errors.Is(err, repository.ErrAPIKeyNotFound) {
		t.Errorf("err = %v, want ErrAPIKeyNotFound", err)
	}
}

func TestGetCurrentPrincipalIsTheAuthenticatedOne(t *testing.T) {
	s := newServices(t)
	alice := types.Principal{ID: uuid.New(), Name: "alice", Groups: []types.Group{}}
	got, err := s.GetCurrentPrincipal(types.WithPrincipal(context.Background(), alice))
	if err != nil || got.ID != alice.ID || got.Name != "alice" {
		t.Errorf("GetCurrentPrincipal = %+v, %v; want alice", got, err)
	}
	if _, err := s.GetCurrentPrincipal(context.Background()); err == nil {
		t.Error("GetCurrentPrincipal without a Principal in ctx succeeded")
	}
}
