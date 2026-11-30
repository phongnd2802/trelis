package service

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
	"golang.org/x/oauth2"

	"github.com/phongnd2802/trelis/internal/config"
	apperrors "github.com/phongnd2802/trelis/internal/errors"
	"github.com/phongnd2802/trelis/internal/logger"
	"github.com/phongnd2802/trelis/internal/types"
)

// fakeTx records the one transaction an MCP server update should use.
type fakeTx struct {
	calls int
	err   error
}

func (f *fakeTx) ExecTx(ctx context.Context, fn func(context.Context) error) error {
	f.calls++
	if f.err != nil {
		return f.err
	}
	return fn(ctx)
}

func TestAURLChangeRequiresTheSecretsAgain(t *testing.T) {
	const (
		oldHeader = "Bearer old-host-marker-4a1c"
		newHeader = "Bearer new-host-marker-9e2d"
	)
	repo := &serviceMCPRepo{}
	manager := &serviceMCPManager{}
	svc := authTestService(t, repo, manager, nil)
	ctx := mcpOperatorContext()

	if _, err := svc.CreateMCPServer(ctx, types.MCPServerCreate{
		Name: "docs", URL: "http://old/mcp", Tools: []string{"a"},
		Auth: &types.MCPServerAuthInput{
			Kind: types.MCPAuthHeader, HeaderName: "Authorization", HeaderValue: strPtr(oldHeader),
		},
	}); err != nil {
		t.Fatalf("CreateMCPServer: %v", err)
	}
	_, err := svc.UpdateMCPServer(ctx, "docs", types.MCPServerUpdate{
		URL: "http://new/mcp", Tools: []string{"a"},
	})
	appErr, ok := apperrors.IsAppError(err)
	if !ok || appErr.Code != apperrors.ErrValidation ||
		!strings.Contains(appErr.Message, "URL changes") {
		t.Fatalf("Update a header server's URL without a value = %v, want a 400 naming the URL change", err)
	}
	if len(manager.applied) != 1 {
		t.Fatalf("applied = %d, want the failed update not to dial", len(manager.applied))
	}
	if _, err := svc.UpdateMCPServer(ctx, "docs", types.MCPServerUpdate{
		URL: "http://new/mcp", Tools: []string{"a"},
		Auth: &types.MCPServerAuthInput{
			Kind: types.MCPAuthHeader, HeaderName: "Authorization", HeaderValue: strPtr(newHeader),
		},
	}); err != nil {
		t.Fatalf("Update with a new header value: %v", err)
	}
	if got := manager.applied[len(manager.applied)-1].HeaderValue; got != newHeader {
		t.Errorf("applied header = %q, want the new value, not the old host's", got)
	}

	// An OAuth pre-registered client secret must be re-entered too.
	if _, err := svc.CreateMCPServer(ctx, types.MCPServerCreate{
		Name: "oauth", URL: "http://old/mcp", Tools: []string{"a"},
		Auth: &types.MCPServerAuthInput{
			Kind: types.MCPAuthOAuth, ClientID: "client-1", ClientSecret: strPtr("old-secret-7f3a"),
		},
	}); err != nil {
		t.Fatalf("CreateMCPServer(oauth): %v", err)
	}
	_, err = svc.UpdateMCPServer(ctx, "oauth", types.MCPServerUpdate{
		URL: "http://new/mcp", Tools: []string{"a"},
		Auth: &types.MCPServerAuthInput{Kind: types.MCPAuthOAuth, ClientID: "client-1"},
	})
	appErr, ok = apperrors.IsAppError(err)
	if !ok || appErr.Code != apperrors.ErrValidation ||
		!strings.Contains(appErr.Message, "client_secret is required") {
		t.Fatalf("Update an OAuth server's URL without its secret = %v, want a 400", err)
	}
	if _, err := svc.UpdateMCPServer(ctx, "oauth", types.MCPServerUpdate{
		URL: "http://new/mcp", Tools: []string{"a"},
		Auth: &types.MCPServerAuthInput{
			Kind: types.MCPAuthOAuth, ClientID: "client-1", ClientSecret: strPtr("new-secret-2b5c"),
		},
	}); err != nil {
		t.Fatalf("Update with a new client secret: %v", err)
	}
	stored := repo.stored[len(repo.stored)-1]
	opened, err := authTestBox(t, 7).Open(stored.OAuthClientSecretEnc, mcpClientSecretAAD(stored.ID))
	if err != nil || string(opened) != "new-secret-2b5c" {
		t.Errorf("client secret = %q, %v; want the new one", opened, err)
	}

	// A DCR client has no secret to re-enter, so its URL may change.
	if _, err := svc.CreateMCPServer(ctx, types.MCPServerCreate{
		Name: "dcr", URL: "http://old/mcp", Tools: []string{"a"},
		Auth: &types.MCPServerAuthInput{Kind: types.MCPAuthOAuth},
	}); err != nil {
		t.Fatalf("CreateMCPServer(dcr): %v", err)
	}
	if _, err := svc.UpdateMCPServer(ctx, "dcr", types.MCPServerUpdate{
		URL: "http://new/mcp", Tools: []string{"a"},
	}); err != nil {
		t.Errorf("Update a DCR server's URL without a secret = %v, want it allowed", err)
	}
}

func TestMarkDropsToolsWhenTheFlagWriteFails(t *testing.T) {
	id := uuid.New()
	repo := &serviceMCPRepo{
		stored: []types.MCPServerRecord{{
			ID: id, Name: "docs", URL: "http://docs/mcp", Tools: []string{"a"},
			AuthKind: types.MCPAuthOAuth,
		}},
		markErr: errors.New("database is down"),
	}
	manager := &serviceMCPManager{}
	svc := authTestService(t, repo, manager, nil)
	if err := svc.MarkMCPOAuthNeedsReconnect(mcpOperatorContext(), "docs", id, nil); err != nil {
		t.Fatalf("MarkMCPOAuthNeedsReconnect = %v, want the failure logged and swallowed", err)
	}
	if len(manager.failed) != 1 || manager.failed[0] != "docs:"+types.MCPFailureNeedsReconnect {
		t.Errorf("failed = %v, want the tools dropped before the flag write", manager.failed)
	}
}

func TestUpdateRunsInOneTransaction(t *testing.T) {
	id := uuid.New()
	repo := &serviceMCPRepo{stored: []types.MCPServerRecord{{
		ID: id, Name: "docs", URL: "http://docs/mcp", Tools: []string{"a"},
		AuthKind: types.MCPAuthOAuth,
	}}}
	repo.tokens = map[uuid.UUID]types.MCPServerOAuthTokenRecord{
		id: {ServerID: id, AccessTokenEnc: []byte{1}, TokenURL: "https://auth/token"},
	}
	manager := &serviceMCPManager{}
	tx := &fakeTx{}
	svc := authTestService(t, repo, manager, nil, WithMCPServerTransactions(tx))
	if _, err := svc.UpdateMCPServer(mcpOperatorContext(), "docs", types.MCPServerUpdate{
		URL: "http://docs/mcp", Tools: []string{"a"},
		Auth: &types.MCPServerAuthInput{Kind: types.MCPAuthNone},
	}); err != nil {
		t.Fatalf("UpdateMCPServer: %v", err)
	}
	if tx.calls != 1 {
		t.Errorf("transactions = %d, want the row and token delete in one", tx.calls)
	}
	if _, ok := repo.tokens[id]; ok {
		t.Error("the token row survived the update")
	}
}

func TestCompleteMCPOAuthWaitsForTheOutcome(t *testing.T) {
	timeout := 2 * time.Second
	repo := &serviceMCPRepo{stored: []types.MCPServerRecord{{
		ID: uuid.New(), Name: "docs", URL: "http://docs/mcp", Tools: []string{"a"},
		AuthKind: types.MCPAuthOAuth, Timeout: &timeout,
	}}}
	svc := authTestService(t, repo, &serviceMCPManager{}, nil)
	flow := svc.flows.add("state-wait", "docs", mcpRootForTest(), 0)
	go func() {
		time.Sleep(30 * time.Millisecond)
		flow.deliverOutcome(nil)
	}()

	start := time.Now()
	if err := svc.CompleteMCPOAuth(mcpOperatorContext(), types.MCPOAuthCallback{
		Code: "code-1", State: "state-wait",
	}); err != nil {
		t.Fatalf("CompleteMCPOAuth: %v", err)
	}
	if elapsed := time.Since(start); elapsed < 25*time.Millisecond {
		t.Errorf("callback returned after %v, want it to wait for the connection outcome", elapsed)
	}
}

func TestCompleteMCPOAuthReportsAFailedOutcome(t *testing.T) {
	timeout := 2 * time.Second
	repo := &serviceMCPRepo{stored: []types.MCPServerRecord{{
		ID: uuid.New(), Name: "docs", URL: "http://docs/mcp", Tools: []string{"a"},
		AuthKind: types.MCPAuthOAuth, Timeout: &timeout,
	}}}
	svc := authTestService(t, repo, &serviceMCPManager{}, nil)
	flow := svc.flows.add("state-fail", "docs", mcpRootForTest(), 0)
	flow.deliverOutcome(errors.New("the exchange was refused"))
	if err := svc.CompleteMCPOAuth(mcpOperatorContext(), types.MCPOAuthCallback{
		Code: "code-1", State: "state-fail",
	}); err == nil {
		t.Fatal("CompleteMCPOAuth = nil error, want the failed outcome reported")
	}
}

func TestCompleteMCPOAuthTimesOutWithoutAnOutcome(t *testing.T) {
	timeout := 20 * time.Millisecond
	repo := &serviceMCPRepo{stored: []types.MCPServerRecord{{
		ID: uuid.New(), Name: "docs", URL: "http://docs/mcp", Tools: []string{"a"},
		AuthKind: types.MCPAuthOAuth, Timeout: &timeout,
	}}}
	svc := authTestService(t, repo, &serviceMCPManager{}, nil)
	svc.flows.add("state-slow", "docs", mcpRootForTest(), 0)

	start := time.Now()
	if err := svc.CompleteMCPOAuth(mcpOperatorContext(), types.MCPOAuthCallback{
		Code: "code-1", State: "state-slow",
	}); err == nil {
		t.Fatal("CompleteMCPOAuth = nil error, want the missing outcome to time out")
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Errorf("callback waited %v, want it bounded by the server timeout", elapsed)
	}
}

func TestCompleteMCPOAuthRefusesAChangedGeneration(t *testing.T) {
	timeout := 20 * time.Millisecond
	// The repository fake ignores the generation on purpose: the service's
	// own guard must be what refuses the callback before the exchange.
	repo := &serviceMCPRepo{
		ignoreGeneration: true,
		stored: []types.MCPServerRecord{{
			ID: uuid.New(), Name: "docs", URL: "http://new/mcp", Tools: []string{"a"},
			AuthKind: types.MCPAuthOAuth, AuthGeneration: 1, Timeout: &timeout,
		}},
	}
	svc := authTestService(t, repo, &serviceMCPManager{}, nil)
	flow := svc.flows.add("state-changed", "docs", mcpRootForTest(), 0)
	if err := svc.CompleteMCPOAuth(mcpOperatorContext(), types.MCPOAuthCallback{
		Code: "code-1", State: "state-changed",
	}); err == nil {
		t.Fatal("CompleteMCPOAuth = nil error, want the changed generation refused")
	}
	result := <-flow.result
	if result.code != "" {
		t.Errorf("the stale authorization code was delivered: %+v", result)
	}
	if result.err == nil {
		t.Error("the fetcher was not failed, want it to stop waiting")
	}
	if len(repo.tokens) != 0 {
		t.Errorf("tokens = %+v, want none saved for the changed generation", repo.tokens)
	}
}

func TestCompleteMCPOAuthRefusesAChangedKind(t *testing.T) {
	timeout := 20 * time.Millisecond
	repo := &serviceMCPRepo{stored: []types.MCPServerRecord{{
		ID: uuid.New(), Name: "docs", URL: "http://docs/mcp", Tools: []string{"a"},
		AuthKind: types.MCPAuthHeader, HeaderName: "Authorization", Timeout: &timeout,
	}}}
	svc := authTestService(t, repo, &serviceMCPManager{}, nil)
	flow := svc.flows.add("state-kind", "docs", mcpRootForTest(), 0)
	if err := svc.CompleteMCPOAuth(mcpOperatorContext(), types.MCPOAuthCallback{
		Code: "code-1", State: "state-kind",
	}); err == nil {
		t.Fatal("CompleteMCPOAuth = nil error, want the non-OAuth kind refused")
	}
	if result := <-flow.result; result.err == nil {
		t.Error("the fetcher was not failed, want it to stop waiting")
	}
}

func TestPruneDropsAnExpiredFlow(t *testing.T) {
	repo := &serviceMCPRepo{}
	svc := authTestService(t, repo, &serviceMCPManager{}, nil)
	expired := svc.flows.add("state-old", "docs", mcpRootForTest(), 0)
	expired.expires = time.Now().Add(-time.Second)
	svc.flows.add("state-new", "docs", mcpRootForTest(), 0)

	svc.flows.mu.Lock()
	defer svc.flows.mu.Unlock()
	if _, ok := svc.flows.pending[sha256.Sum256([]byte("state-old"))]; ok {
		t.Error("the expired flow survived pruneLocked")
	}
	if len(svc.flows.pending) != 1 {
		t.Errorf("pending flows = %d, want only the live one", len(svc.flows.pending))
	}
}

func TestConnectTimesOutWhenNoFlowStarts(t *testing.T) {
	timeout := 20 * time.Millisecond
	repo := &serviceMCPRepo{stored: []types.MCPServerRecord{{
		ID: uuid.New(), Name: "docs", URL: "http://docs/mcp", Tools: []string{"a"},
		AuthKind: types.MCPAuthOAuth, Timeout: &timeout,
	}}}
	manager := &serviceMCPManager{delay: 200 * time.Millisecond}
	svc := authTestService(t, repo, manager, nil)

	start := time.Now()
	_, err := svc.ConnectMCPServer(mcpOperatorContext(), "docs")
	appErr, ok := apperrors.IsAppError(err)
	if !ok || appErr.HTTPCode != http.StatusBadGateway || !strings.Contains(appErr.Message, "timeout") {
		t.Fatalf("Connect = %v, want a 502 naming timeout", err)
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Errorf("Connect waited %v, want the URL wait bounded by the server timeout", elapsed)
	}
}

func TestFinishConnectReappliesAChangedDefinition(t *testing.T) {
	current := types.MCPServerRecord{
		ID: uuid.New(), Name: "docs", URL: "http://new/mcp", Tools: []string{"a"},
		AuthKind: types.MCPAuthNone,
	}
	repo := &serviceMCPRepo{stored: []types.MCPServerRecord{current}}
	manager := &serviceMCPManager{}
	svc := authTestService(t, repo, manager, nil)
	before := current
	before.URL = "http://old/mcp"

	if err := svc.finishConnect(mcpOperatorContext(), "docs", &before, mcpRootForTest(),
		types.MCPConnectionStatus{Connected: true}); err != nil {
		t.Fatalf("finishConnect: %v", err)
	}
	if len(manager.applied) != 1 || manager.applied[0].URL != "http://new/mcp" {
		t.Errorf("applied = %+v, want the current row re-applied", manager.applied)
	}
}

func TestFinishConnectRemovesADeletedServer(t *testing.T) {
	repo := &serviceMCPRepo{}
	manager := &serviceMCPManager{}
	svc := authTestService(t, repo, manager, nil)
	record := types.MCPServerRecord{ID: uuid.New(), Name: "docs", URL: "http://docs/mcp",
		AuthKind: types.MCPAuthOAuth}
	if err := svc.finishConnect(mcpOperatorContext(), "docs", &record, mcpRootForTest(),
		types.MCPConnectionStatus{Connected: true}); err == nil {
		t.Fatal("finishConnect = nil error, want the deleted row reported")
	}
	if len(manager.removed) != 1 || manager.removed[0] != "docs" {
		t.Errorf("removed = %v, want the deleted server's session dropped", manager.removed)
	}
}

func TestFinishConnectFailsClosedOnAStorageError(t *testing.T) {
	repo := &serviceMCPRepo{getErr: errors.New("database is down")}
	manager := &serviceMCPManager{}
	svc := authTestService(t, repo, manager, nil)
	record := types.MCPServerRecord{ID: uuid.New(), Name: "docs", URL: "http://docs/mcp",
		AuthKind: types.MCPAuthOAuth}
	if err := svc.finishConnect(mcpOperatorContext(), "docs", &record, mcpRootForTest(),
		types.MCPConnectionStatus{Connected: true}); err == nil {
		t.Fatal("finishConnect = nil error, want the storage failure returned")
	}
	if len(manager.removed) != 0 {
		t.Errorf("removed = %v, want a storage error not treated as a deleted row", manager.removed)
	}
	if len(manager.failed) != 1 || manager.failed[0] != "docs:"+types.MCPFailureStorage {
		t.Errorf("failed = %v, want the entry failed closed with storage", manager.failed)
	}
}

func TestSaveMCPOAuthTokenIgnoresAStaleGeneration(t *testing.T) {
	record := types.MCPServerRecord{
		ID: uuid.New(), Name: "docs", URL: "http://docs/mcp", Tools: []string{"a"},
		AuthKind: types.MCPAuthOAuth,
	}
	repo := &serviceMCPRepo{stored: []types.MCPServerRecord{record}}
	svc := authTestService(t, repo, &serviceMCPManager{}, nil)
	err := svc.SaveMCPOAuthToken(mcpOperatorContext(), "docs", record.ID, 1, &types.MCPOAuthToken{
		AccessToken: "stale-access", TokenURL: "https://auth/token", ClientID: "client-1",
	})
	if err != nil {
		t.Fatalf("SaveMCPOAuthToken: %v", err)
	}
	if _, ok := repo.tokens[record.ID]; ok {
		t.Error("a token issued under an older auth generation was written")
	}
}

func TestMCPStringsRedactSecrets(t *testing.T) {
	const marker = "string-secret-marker-6d1f"
	rendered := []string{
		fmt.Sprintf("%v", types.MCPOAuthToken{
			AccessToken: marker, RefreshToken: marker, ClientSecret: marker,
			ClientID: "client-1", TokenURL: "https://auth/token",
		}),
		fmt.Sprintf("%v", config.MCPServer{
			Name: "docs", HeaderName: "Authorization", HeaderValue: marker,
			Auth: types.MCPAuthHeader,
		}),
	}
	for _, value := range rendered {
		if strings.Contains(value, marker) {
			t.Errorf("%q carries the secret", value)
		}
	}
}

func TestAFailedExchangeBodyNeverReachesTheLogs(t *testing.T) {
	const marker = "token-endpoint-body-marker-9d3a"
	core, logs := observer.New(zapcore.InfoLevel)
	ctx := logger.WithContext(mcpOperatorContext(), zap.New(core))
	timeout := 2 * time.Second
	repo := &serviceMCPRepo{stored: []types.MCPServerRecord{{
		ID: uuid.New(), Name: "docs", URL: "http://docs/mcp", Tools: []string{"a"},
		AuthKind: types.MCPAuthOAuth, Timeout: &timeout,
	}}}
	svc := authTestService(t, repo, &serviceMCPManager{}, nil)
	flow := svc.flows.add("state-body", "docs", mcpRootForTest(), 0)
	// The SDK's token exchange error carries the endpoint's response body in
	// its text when the body has no OAuth error code; only a classified cause
	// may reach a record.
	outcome := fmt.Errorf("token exchange: %w", &oauth2.RetrieveError{
		Response: &http.Response{Status: "500 Internal Server Error"},
		Body:     []byte(`{"detail":"` + marker + `"}`),
	})
	flow.deliverOutcome(outcome)
	if err := svc.CompleteMCPOAuth(ctx, types.MCPOAuthCallback{
		Code: "code-1", State: "state-body",
	}); err == nil {
		t.Fatal("CompleteMCPOAuth = nil error, want the failed exchange reported")
	}

	for _, entry := range logs.All() {
		if strings.Contains(entry.Message, marker) {
			t.Errorf("log message %q carries the vendor body", entry.Message)
		}
		for key, value := range entry.ContextMap() {
			if strings.Contains(fmt.Sprint(value), marker) {
				t.Errorf("log field %q = %v carries the vendor body", key, value)
			}
		}
	}
	failed := logs.FilterMessage("mcp: oauth callback failed").All()
	if len(failed) != 1 {
		t.Fatalf("callback failure logs = %v, want one", logs.All())
	}
	if got := failed[0].ContextMap()["cause"]; got != types.MCPFailureTransport {
		t.Errorf("cause = %v, want the classified %q", got, types.MCPFailureTransport)
	}
}
