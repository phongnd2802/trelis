package service

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"

	"github.com/phongnd2802/trelis/internal/config"
	apperrors "github.com/phongnd2802/trelis/internal/errors"
	"github.com/phongnd2802/trelis/internal/logger"
	"github.com/phongnd2802/trelis/internal/secrets"
	"github.com/phongnd2802/trelis/internal/types"
)

// authTestKey is the AES key the auth tests seal with.
func authTestKey(fill byte) []byte { return bytes.Repeat([]byte{fill}, secrets.KeySize) }

// authTestBox is a configured secret box for the auth tests.
func authTestBox(t *testing.T, fill byte) *secrets.Box {
	t.Helper()
	box, err := secrets.New(authTestKey(fill))
	if err != nil {
		t.Fatalf("secrets.New: %v", err)
	}
	return box
}

// authTestService is the concrete service over the stubs, so a test can reach
// the pending OAuth flows.
func authTestService(t *testing.T, repo *serviceMCPRepo, manager *serviceMCPManager,
	configured []config.MCPServer, opts ...MCPServerServiceOption,
) *mcpServerService {
	t.Helper()
	base := []MCPServerServiceOption{
		WithMCPServerSecrets(authTestBox(t, 7)),
		WithMCPServerPublicURL("https://trelis.example.com"),
	}
	svc := NewMCPServerService(repo, manager, configured, append(base, opts...)...)
	return svc.(*mcpServerService)
}

func strPtr(value string) *string { return &value }

func TestCreateHeaderAuthSealsTheValueAndSendsIt(t *testing.T) {
	const marker = "Bearer header-secret-4a9e"
	repo := &serviceMCPRepo{}
	manager := &serviceMCPManager{}
	svc := authTestService(t, repo, manager, nil)
	ctx := mcpOperatorContext()

	created, err := svc.CreateMCPServer(ctx, types.MCPServerCreate{
		Name: "docs", URL: "http://docs/mcp", Tools: []string{"search"},
		Auth: &types.MCPServerAuthInput{
			Kind: types.MCPAuthHeader, HeaderName: "Authorization", HeaderValue: strPtr(marker),
		},
	})
	if err != nil {
		t.Fatalf("CreateMCPServer: %v", err)
	}
	if created.Auth.Kind != types.MCPAuthHeader ||
		created.Auth.HeaderName != "Authorization" || !created.Auth.HeaderValueSet {
		t.Errorf("created auth = %+v, want the header marked set", created.Auth)
	}
	if len(repo.stored) != 1 {
		t.Fatalf("stored = %+v, want one row", repo.stored)
	}
	stored := repo.stored[0]
	if bytes.Contains(stored.HeaderValueEnc, []byte(marker)) {
		t.Error("the stored value is not ciphertext")
	}
	opened, err := authTestBox(t, 7).Open(stored.HeaderValueEnc, mcpHeaderValueAAD(stored.ID))
	if err != nil || string(opened) != marker {
		t.Errorf("stored value = %q, %v; want the sealed header", opened, err)
	}
	if len(manager.applied) != 1 || manager.applied[0].Auth != types.MCPAuthHeader ||
		manager.applied[0].HeaderName != "Authorization" ||
		manager.applied[0].HeaderValue != marker {
		t.Errorf("applied = %+v, want the plaintext header on the dial", manager.applied)
	}

	body, err := json.Marshal(created)
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	if strings.Contains(string(body), marker) || strings.Contains(string(body), "header-secret") {
		t.Errorf("response body = %s, want no secret value", body)
	}
}

func TestHeaderAndOAuthNeedTheSecretKey(t *testing.T) {
	repo := &serviceMCPRepo{}
	manager := &serviceMCPManager{}
	svc := NewMCPServerService(repo, manager, nil,
		WithMCPServerPublicURL("https://trelis.example.com"))
	ctx := mcpOperatorContext()

	for _, input := range []*types.MCPServerAuthInput{
		{Kind: types.MCPAuthHeader, HeaderName: "Authorization", HeaderValue: strPtr("Bearer x")},
		{Kind: types.MCPAuthOAuth, ClientID: "client-1"},
	} {
		_, err := svc.CreateMCPServer(ctx, types.MCPServerCreate{
			Name: "docs", URL: "http://docs/mcp", Tools: []string{"search"}, Auth: input,
		})
		appErr, ok := apperrors.IsAppError(err)
		if !ok || appErr.HTTPCode != http.StatusConflict ||
			!strings.Contains(appErr.Message, "TRELIS_SECRET_KEY") {
			t.Errorf("create %s without a key = %v, want the fixed 409", input.Kind, err)
		}
	}
	if len(repo.stored) != 0 || len(manager.applied) != 0 {
		t.Errorf("stored = %v, applied = %v; want nothing saved or dialled", repo.stored, manager.applied)
	}

	// None needs no secret, so it is saved without a key.
	if _, err := svc.CreateMCPServer(ctx, types.MCPServerCreate{
		Name: "plain", URL: "http://plain/mcp", Tools: []string{"search"},
	}); err != nil {
		t.Errorf("create none without a key = %v, want it saved", err)
	}
}

func TestAuthValidationRejectsFieldsTheKindDoesNotAllow(t *testing.T) {
	repo := &serviceMCPRepo{}
	manager := &serviceMCPManager{}
	svc := authTestService(t, repo, manager, nil)
	ctx := mcpOperatorContext()

	cases := []struct {
		name  string
		input *types.MCPServerAuthInput
		want  string
	}{
		{"none with a field", &types.MCPServerAuthInput{Kind: types.MCPAuthNone, HeaderName: "X-Key"},
			"must not set"},
		{"unknown kind", &types.MCPServerAuthInput{Kind: "basic"}, "must be"},
		{"header without a name", &types.MCPServerAuthInput{Kind: types.MCPAuthHeader,
			HeaderValue: strPtr("x")}, "header_name is required"},
		{"header with a space", &types.MCPServerAuthInput{Kind: types.MCPAuthHeader,
			HeaderName: "Bad Header", HeaderValue: strPtr("x")}, "valid HTTP header name"},
		{"reserved header", &types.MCPServerAuthInput{Kind: types.MCPAuthHeader,
			HeaderName: "Mcp-Session-Id", HeaderValue: strPtr("x")}, "reserved"},
		{"reserved host", &types.MCPServerAuthInput{Kind: types.MCPAuthHeader,
			HeaderName: "Host", HeaderValue: strPtr("x")}, "reserved"},
		{"header without a value", &types.MCPServerAuthInput{Kind: types.MCPAuthHeader,
			HeaderName: "Authorization"}, "header_value is required"},
		{"empty header value", &types.MCPServerAuthInput{Kind: types.MCPAuthHeader,
			HeaderName: "Authorization", HeaderValue: strPtr("")}, "must not be empty"},
		{"secret without a client id", &types.MCPServerAuthInput{Kind: types.MCPAuthOAuth,
			ClientSecret: strPtr("s")}, "client_id is required"},
		{"empty client secret", &types.MCPServerAuthInput{Kind: types.MCPAuthOAuth,
			ClientID: "c", ClientSecret: strPtr("")}, "must not be empty"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := svc.CreateMCPServer(ctx, types.MCPServerCreate{
				Name: "docs", URL: "http://docs/mcp", Tools: []string{"search"}, Auth: tc.input,
			})
			appErr, ok := apperrors.IsAppError(err)
			if !ok || appErr.Code != apperrors.ErrValidation ||
				!strings.Contains(appErr.Message, tc.want) {
				t.Errorf("create = %v, want a 400 naming %q", err, tc.want)
			}
		})
	}
	if len(repo.stored) != 0 {
		t.Errorf("stored = %+v, want no invalid server", repo.stored)
	}
}

func TestUpdateKeepsAnOmittedSecretAndReplacesANewOne(t *testing.T) {
	const first, second = "Bearer first-7c2a", "Bearer second-9d4b"
	repo := &serviceMCPRepo{}
	manager := &serviceMCPManager{}
	svc := authTestService(t, repo, manager, nil)
	ctx := mcpOperatorContext()

	if _, err := svc.CreateMCPServer(ctx, types.MCPServerCreate{
		Name: "docs", URL: "http://docs/mcp", Tools: []string{"search"},
		Auth: &types.MCPServerAuthInput{
			Kind: types.MCPAuthHeader, HeaderName: "Authorization", HeaderValue: strPtr(first),
		},
	}); err != nil {
		t.Fatalf("CreateMCPServer: %v", err)
	}
	if _, err := svc.UpdateMCPServer(ctx, "docs", types.MCPServerUpdate{
		URL: "http://docs/mcp", Tools: []string{"lookup"},
	}); err != nil {
		t.Fatalf("UpdateMCPServer without auth: %v", err)
	}
	if got := manager.applied[len(manager.applied)-1].HeaderValue; got != first {
		t.Errorf("applied header = %q, want the kept %q", got, first)
	}

	if _, err := svc.UpdateMCPServer(ctx, "docs", types.MCPServerUpdate{
		URL: "http://docs/mcp", Tools: []string{"lookup"},
		Auth: &types.MCPServerAuthInput{
			Kind: types.MCPAuthHeader, HeaderName: "Authorization", HeaderValue: strPtr(second),
		},
	}); err != nil {
		t.Fatalf("UpdateMCPServer with a new value: %v", err)
	}
	if got := manager.applied[len(manager.applied)-1].HeaderValue; got != second {
		t.Errorf("applied header = %q, want the new %q", got, second)
	}

	// The header name may be omitted when the stored kind is already header.
	if _, err := svc.UpdateMCPServer(ctx, "docs", types.MCPServerUpdate{
		URL: "http://docs/mcp", Tools: []string{"lookup"},
		Auth: &types.MCPServerAuthInput{Kind: types.MCPAuthHeader},
	}); err != nil {
		t.Fatalf("UpdateMCPServer with the name omitted: %v", err)
	}
	if got := manager.applied[len(manager.applied)-1]; got.HeaderName != "Authorization" ||
		got.HeaderValue != second {
		t.Errorf("applied = %+v, want the stored name and value kept", got)
	}
}

func TestChangingTheAuthKindOrEndpointDropsWhatNoLongerApplies(t *testing.T) {
	repo := &serviceMCPRepo{}
	manager := &serviceMCPManager{}
	svc := authTestService(t, repo, manager, nil)
	ctx := mcpOperatorContext()

	if _, err := svc.CreateMCPServer(ctx, types.MCPServerCreate{
		Name: "docs", URL: "http://docs/mcp", Tools: []string{"search"},
		Auth: &types.MCPServerAuthInput{
			Kind: types.MCPAuthOAuth, ClientID: "client-1", ClientSecret: strPtr("client-secret-1"),
		},
	}); err != nil {
		t.Fatalf("CreateMCPServer: %v", err)
	}
	id := repo.stored[0].ID
	repo.tokens = map[uuid.UUID]types.MCPServerOAuthTokenRecord{
		id: {ServerID: id, AccessTokenEnc: []byte{1}, TokenURL: "https://auth/token", ClientID: "client-1"},
	}

	// A new client id drops the token row and the old client secret.
	updated, err := svc.UpdateMCPServer(ctx, "docs", types.MCPServerUpdate{
		URL: "http://docs/mcp", Tools: []string{"search"},
		Auth: &types.MCPServerAuthInput{Kind: types.MCPAuthOAuth, ClientID: "client-2"},
	})
	if err != nil {
		t.Fatalf("UpdateMCPServer(new client): %v", err)
	}
	if _, ok := repo.tokens[id]; ok {
		t.Error("the token row survived a client id change")
	}
	if updated.Auth.ClientID != "client-2" || updated.Auth.ClientSecretSet {
		t.Errorf("updated auth = %+v, want the new client and no secret", updated.Auth)
	}

	// A new endpoint drops the token row too.
	repo.tokens = map[uuid.UUID]types.MCPServerOAuthTokenRecord{
		id: {ServerID: id, AccessTokenEnc: []byte{1}, TokenURL: "https://auth/token", ClientID: "client-2"},
	}
	if _, err := svc.UpdateMCPServer(ctx, "docs", types.MCPServerUpdate{
		URL: "http://docs:9000/mcp", Tools: []string{"search"},
	}); err != nil {
		t.Fatalf("UpdateMCPServer(new url): %v", err)
	}
	if _, ok := repo.tokens[id]; ok {
		t.Error("the token row survived an endpoint change")
	}

	// Switching away from header drops the header value; switching back needs
	// a new one.
	if _, err := svc.UpdateMCPServer(ctx, "docs", types.MCPServerUpdate{
		URL: "http://docs:9000/mcp", Tools: []string{"search"},
		Auth: &types.MCPServerAuthInput{
			Kind: types.MCPAuthHeader, HeaderName: "Authorization", HeaderValue: strPtr("Bearer x"),
		},
	}); err != nil {
		t.Fatalf("UpdateMCPServer(header): %v", err)
	}
	if _, err := svc.UpdateMCPServer(ctx, "docs", types.MCPServerUpdate{
		URL: "http://docs:9000/mcp", Tools: []string{"search"},
		Auth: &types.MCPServerAuthInput{Kind: types.MCPAuthNone},
	}); err != nil {
		t.Fatalf("UpdateMCPServer(none): %v", err)
	}
	if repo.stored[0].HeaderValueEnc != nil || repo.stored[0].HeaderName != "" {
		t.Errorf("stored = %+v, want the header dropped", repo.stored[0])
	}
	_, err = svc.UpdateMCPServer(ctx, "docs", types.MCPServerUpdate{
		URL: "http://docs:9000/mcp", Tools: []string{"search"},
		Auth: &types.MCPServerAuthInput{Kind: types.MCPAuthHeader, HeaderName: "Authorization"},
	})
	appErr, ok := apperrors.IsAppError(err)
	if !ok || appErr.Code != apperrors.ErrValidation {
		t.Errorf("switching back to header without a value = %v, want a 400", err)
	}
}

func TestStoredServerWithAMissingOrUnreadableSecretIsNotDialled(t *testing.T) {
	record := types.MCPServerRecord{
		ID: uuid.New(), Name: "docs", URL: "http://docs/mcp", Tools: []string{"search"},
		AuthKind: types.MCPAuthHeader, HeaderName: "Authorization",
		HeaderValueEnc: []byte{1, 2, 3},
	}
	cases := []struct {
		name string
		box  *secrets.Box
		want string
	}{
		{"no key", nil, types.MCPFailureSecretKeyMissing},
		{"wrong key", authTestBox(t, 8), types.MCPFailureSecretUnreadable},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			repo := &serviceMCPRepo{stored: []types.MCPServerRecord{record}}
			manager := &serviceMCPManager{}
			svc := NewMCPServerService(repo, manager, nil,
				WithMCPServerSecrets(tc.box), WithMCPServerPublicURL("https://trelis.example.com"))
			ctx := mcpOperatorContext()
			if err := svc.LoadStoredMCPServers(ctx); err != nil {
				t.Fatalf("LoadStoredMCPServers: %v", err)
			}
			if len(manager.applied) != 0 {
				t.Errorf("applied = %+v, want the server not dialled", manager.applied)
			}
			if len(manager.failed) != 1 || manager.failed[0] != "docs:"+tc.want {
				t.Errorf("failed = %v, want docs:%s", manager.failed, tc.want)
			}
			servers, err := svc.ListMCPServers(ctx)
			if err != nil {
				t.Fatalf("ListMCPServers: %v", err)
			}
			if len(servers) != 1 || servers[0].Status != types.MCPStateFailed ||
				servers[0].LastError == nil || servers[0].LastError.Cause != tc.want {
				t.Errorf("listed = %+v, want failed with %s", servers, tc.want)
			}
		})
	}

	// An oauth row whose token ciphertext cannot be opened is the same: no
	// dial, secret_unreadable.
	oauthRecord := record
	oauthRecord.AuthKind = types.MCPAuthOAuth
	oauthRecord.HeaderName, oauthRecord.HeaderValueEnc = "", nil
	repo := &serviceMCPRepo{
		stored: []types.MCPServerRecord{oauthRecord},
		tokens: map[uuid.UUID]types.MCPServerOAuthTokenRecord{
			oauthRecord.ID: {ServerID: oauthRecord.ID, AccessTokenEnc: []byte{6, 6}, TokenURL: "https://auth/token"},
		},
	}
	manager := &serviceMCPManager{}
	svc := authTestService(t, repo, manager, nil)
	if err := svc.LoadStoredMCPServers(mcpOperatorContext()); err != nil {
		t.Fatalf("LoadStoredMCPServers(oauth): %v", err)
	}
	if len(manager.failed) != 1 || manager.failed[0] != "docs:"+types.MCPFailureSecretUnreadable {
		t.Errorf("failed = %v, want docs:%s", manager.failed, types.MCPFailureSecretUnreadable)
	}
}

func TestListReportsAuthWithoutTheSecretsAndTheOAuthStates(t *testing.T) {
	id := uuid.New()
	repo := &serviceMCPRepo{
		stored: []types.MCPServerRecord{{
			ID: id, Name: "docs", URL: "http://docs/mcp", Tools: []string{"search"},
			AuthKind: types.MCPAuthOAuth, OAuthClientID: "client-1",
			OAuthClientSecretEnc: []byte{1}, HeaderName: "Authorization", HeaderValueEnc: []byte{2},
		}},
		tokens: map[uuid.UUID]types.MCPServerOAuthTokenRecord{
			id: {ServerID: id, AccessTokenEnc: []byte{3}, TokenURL: "https://auth/token"},
		},
	}
	manager := &serviceMCPManager{statuses: map[string]types.MCPConnectionStatus{
		"docs": {Failure: &types.MCPFailure{Cause: types.MCPFailureNotConnected}},
	}}
	svc := authTestService(t, repo, manager, nil)

	servers, err := svc.ListMCPServers(mcpOperatorContext())
	if err != nil {
		t.Fatalf("ListMCPServers: %v", err)
	}
	if len(servers) != 1 {
		t.Fatalf("servers = %+v, want one", servers)
	}
	auth := servers[0].Auth
	if auth.Kind != types.MCPAuthOAuth || auth.ClientID != "client-1" ||
		!auth.ClientSecretSet || !auth.HeaderValueSet || !auth.OAuthConnected {
		t.Errorf("auth = %+v, want every set flag without a value", auth)
	}
	if servers[0].Status != types.MCPStateNotConnected {
		t.Errorf("status = %q, want %q", servers[0].Status, types.MCPStateNotConnected)
	}

	// A token row flagged needs_reconnect is its own state.
	manager.statuses["docs"] = types.MCPConnectionStatus{
		Failure: &types.MCPFailure{Cause: types.MCPFailureNeedsReconnect},
	}
	servers, err = svc.ListMCPServers(mcpOperatorContext())
	if err != nil {
		t.Fatalf("ListMCPServers: %v", err)
	}
	if servers[0].Status != types.MCPStateNeedsReconnect || servers[0].Auth.OAuthConnected == false {
		t.Errorf("server = %+v, want needs_reconnect", servers[0])
	}
}

func TestConnectRefusesWhatCannotStartAFlow(t *testing.T) {
	header := types.MCPServerRecord{
		ID: uuid.New(), Name: "header", URL: "http://header/mcp", Tools: []string{"a"},
		AuthKind: types.MCPAuthHeader, HeaderName: "Authorization",
	}
	oauth := types.MCPServerRecord{
		ID: uuid.New(), Name: "oauth", URL: "http://oauth/mcp", Tools: []string{"a"},
		AuthKind: types.MCPAuthOAuth,
	}
	repo := &serviceMCPRepo{stored: []types.MCPServerRecord{header, oauth}}
	manager := &serviceMCPManager{}
	yaml := []config.MCPServer{{Name: "yaml", Transport: config.MCPTransportHTTP}}
	svc := authTestService(t, repo, manager, yaml)
	ctx := mcpOperatorContext()

	cases := []struct {
		name   string
		svc    *mcpServerService
		want   int
		detail string
	}{
		{"unknown", svc, http.StatusNotFound, "not found"},
		{"config name", svc, http.StatusConflict, "defined in config"},
		{"not oauth", svc, http.StatusConflict, "does not use oauth"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := tc.svc.ConnectMCPServer(ctx, map[string]string{
				"unknown": "missing", "config name": "yaml", "not oauth": "header",
			}[tc.name])
			appErr, ok := apperrors.IsAppError(err)
			if !ok || appErr.HTTPCode != tc.want ||
				!strings.Contains(strings.ToLower(appErr.Message), tc.detail) {
				t.Errorf("Connect = %v, want %d naming %q", err, tc.want, tc.detail)
			}
		})
	}

	noKey := NewMCPServerService(repo, manager, nil,
		WithMCPServerPublicURL("https://trelis.example.com"))
	if _, err := noKey.ConnectMCPServer(ctx, "oauth"); err == nil ||
		!strings.Contains(err.Error(), "TRELIS_SECRET_KEY") {
		t.Errorf("Connect without a key = %v, want the fixed 409", err)
	}

	noURL := NewMCPServerService(repo, manager, nil, WithMCPServerSecrets(authTestBox(t, 7)))
	if _, err := noURL.ConnectMCPServer(ctx, "oauth"); err == nil ||
		!strings.Contains(err.Error(), "server.public_url") {
		t.Errorf("Connect without a public URL = %v, want the fixed 409", err)
	}
}

func TestCompleteMCPOAuthDeliversEachStateOnceAndExpires(t *testing.T) {
	repo := &serviceMCPRepo{stored: []types.MCPServerRecord{
		{ID: uuid.New(), Name: "docs", URL: "http://docs/mcp", Tools: []string{"a"},
			AuthKind: types.MCPAuthOAuth},
	}}
	manager := &serviceMCPManager{}
	svc := authTestService(t, repo, manager, nil)
	ctx := mcpOperatorContext()
	principal := mcpRootForTest()

	flow := svc.flows.add("state-once", "docs", principal, 0)
	flow.deliverOutcome(nil)
	err := svc.CompleteMCPOAuth(ctx, types.MCPOAuthCallback{
		Code: "code-1", State: "state-once", Iss: "https://issuer",
	})
	if err != nil {
		t.Fatalf("CompleteMCPOAuth: %v", err)
	}
	result := <-flow.result
	if result.err != nil || result.code != "code-1" || result.state != "state-once" ||
		result.iss != "https://issuer" {
		t.Errorf("delivered = %+v, want the code, state and issuer", result)
	}
	if err := svc.CompleteMCPOAuth(ctx, types.MCPOAuthCallback{
		Code: "code-1", State: "state-once",
	}); err == nil {
		t.Error("a second use of the state = nil error, want the generic failure")
	}
	if err := svc.CompleteMCPOAuth(ctx, types.MCPOAuthCallback{
		Code: "code-1", State: "never-registered",
	}); err == nil {
		t.Error("an unknown state = nil error, want the generic failure")
	}

	expired := svc.flows.add("state-expired", "docs", principal, 0)
	expired.expires = time.Now().Add(-time.Second)
	if err := svc.CompleteMCPOAuth(ctx, types.MCPOAuthCallback{
		Code: "code-1", State: "state-expired",
	}); err == nil {
		t.Error("an expired state = nil error, want the generic failure")
	}

	deleted := svc.flows.add("state-deleted", "gone", principal, 0)
	if err := svc.CompleteMCPOAuth(ctx, types.MCPOAuthCallback{
		Code: "code-1", State: "state-deleted",
	}); err == nil {
		t.Error("a deleted server's state = nil error, want the generic failure")
	}
	if result := <-deleted.result; result.err == nil {
		t.Error("the deleted server's flow was not failed")
	}

	denied := svc.flows.add("state-denied", "docs", principal, 0)
	if err := svc.CompleteMCPOAuth(ctx, types.MCPOAuthCallback{
		Error: "access_denied", State: "state-denied",
	}); err == nil {
		t.Error("a denied consent = nil error, want the generic failure")
	}
	if result := <-denied.result; result.err == nil {
		t.Error("a denied consent did not fail its flow")
	}
}

func mcpRootForTest() uuid.UUID {
	return uuid.MustParse("0190d2a8-0000-7000-8000-0000000000f1")
}

func TestOAuthSecretsNeverReachTheLogs(t *testing.T) {
	const marker = "log-secret-marker-27c4"
	core, logs := observer.New(zapcore.DebugLevel)
	ctx := logger.WithContext(mcpOperatorContext(), zap.New(core))

	repo := &serviceMCPRepo{stored: []types.MCPServerRecord{
		{ID: uuid.New(), Name: "docs", URL: "http://docs/mcp", Tools: []string{"a"},
			AuthKind: types.MCPAuthOAuth},
	}}
	manager := &serviceMCPManager{}
	svc := authTestService(t, repo, manager, nil)

	// A stored token, a refused token and a callback whose query carries the
	// marker: none of it may reach a field.
	token := &types.MCPOAuthToken{
		AccessToken: "access-" + marker, RefreshToken: "refresh-" + marker,
		ClientID: "client", ClientSecret: "secret-" + marker,
		TokenURL: "https://auth/token", Scopes: []string{"read"},
	}
	if err := svc.SaveMCPOAuthToken(ctx, "docs", repo.stored[0].ID, 0, token); err != nil {
		t.Fatalf("SaveMCPOAuthToken: %v", err)
	}
	if err := svc.MarkMCPOAuthNeedsReconnect(ctx, "docs", repo.stored[0].ID, nil); err != nil {
		t.Fatalf("MarkMCPOAuthNeedsReconnect: %v", err)
	}
	flow := svc.flows.add("state-"+marker, "docs", mcpRootForTest(), 0)
	flow.deliverOutcome(nil)
	if err := svc.CompleteMCPOAuth(ctx, types.MCPOAuthCallback{
		Code: "code-" + marker, State: "state-" + marker, Iss: "iss-" + marker,
	}); err != nil {
		t.Fatalf("CompleteMCPOAuth: %v", err)
	}
	_ = svc.CompleteMCPOAuth(ctx, types.MCPOAuthCallback{
		Error: "denied-" + marker, State: "state-" + marker,
	})

	for _, entry := range logs.All() {
		if strings.Contains(entry.Message, marker) {
			t.Errorf("log message %q carries the marker", entry.Message)
		}
		for key, value := range entry.ContextMap() {
			if strings.Contains(key, marker) || strings.Contains(fmt.Sprint(value), marker) {
				t.Errorf("log field %q = %v carries the marker", key, value)
			}
		}
	}
}

func TestOAuthCallbackLogsOnlyTheServerAndPrincipal(t *testing.T) {
	core, logs := observer.New(zapcore.InfoLevel)
	ctx := logger.WithContext(mcpOperatorContext(), zap.New(core))
	repo := &serviceMCPRepo{stored: []types.MCPServerRecord{
		{ID: uuid.New(), Name: "docs", URL: "http://docs/mcp", Tools: []string{"a"},
			AuthKind: types.MCPAuthOAuth},
	}}
	svc := authTestService(t, repo, &serviceMCPManager{}, nil)
	flow := svc.flows.add("state", "docs", mcpRootForTest(), 0)
	flow.deliverOutcome(nil)
	if err := svc.CompleteMCPOAuth(ctx, types.MCPOAuthCallback{
		Code: "code-1", State: "state",
	}); err != nil {
		t.Fatalf("CompleteMCPOAuth: %v", err)
	}

	entries := logs.FilterMessage("mcp: oauth callback received").All()
	if len(entries) != 1 {
		t.Fatalf("callback logs = %v, want one", logs.All())
	}
	fields := entries[0].ContextMap()
	if len(fields) != 2 || fields["server"] != "docs" || fields["principal"] != mcpRootForTest().String() {
		t.Errorf("log fields = %v, want only the server and principal", fields)
	}
}

func TestASecretCopiedToAnotherRowDoesNotOpen(t *testing.T) {
	box := authTestBox(t, 7)
	sealed, err := box.Seal([]byte("value"), mcpHeaderValueAAD(uuid.New()))
	if err != nil {
		t.Fatalf("Seal: %v", err)
	}
	if _, err := box.Open(sealed, mcpHeaderValueAAD(uuid.New())); err == nil {
		t.Error("a ciphertext copied to another row opened, want a failure")
	}
	if _, err := box.Open(sealed, mcpClientSecretAAD(uuid.New())); err == nil {
		t.Error("a ciphertext copied to another field opened, want a failure")
	}
}

func TestUpdateAnUnknownStoredNameIsNotFound(t *testing.T) {
	repo := &serviceMCPRepo{}
	svc := authTestService(t, repo, &serviceMCPManager{}, nil)
	_, err := svc.UpdateMCPServer(mcpOperatorContext(), "missing", types.MCPServerUpdate{
		URL: "http://docs/mcp", Tools: []string{"a"},
	})
	appErr, ok := apperrors.IsAppError(err)
	if !ok || appErr.Code != apperrors.ErrNotFound {
		t.Errorf("Update an unknown name = %v, want not found", err)
	}
}

func TestUpdateDoesNotKeepAStoredClientSecretUnderANewClient(t *testing.T) {
	repo := &serviceMCPRepo{}
	manager := &serviceMCPManager{}
	svc := authTestService(t, repo, manager, nil)
	ctx := mcpOperatorContext()
	if _, err := svc.CreateMCPServer(ctx, types.MCPServerCreate{
		Name: "docs", URL: "http://docs/mcp", Tools: []string{"a"},
		Auth: &types.MCPServerAuthInput{
			Kind: types.MCPAuthOAuth, ClientID: "client-1", ClientSecret: strPtr("secret-1"),
		},
	}); err != nil {
		t.Fatalf("CreateMCPServer: %v", err)
	}
	if _, err := svc.UpdateMCPServer(ctx, "docs", types.MCPServerUpdate{
		URL: "http://docs/mcp", Tools: []string{"a"},
		Auth: &types.MCPServerAuthInput{
			Kind: types.MCPAuthOAuth, ClientID: "client-2", ClientSecret: strPtr("secret-2"),
		},
	}); err != nil {
		t.Fatalf("UpdateMCPServer: %v", err)
	}
	stored := repo.stored[0]
	if stored.OAuthClientID != "client-2" || stored.OAuthClientSecretEnc == nil {
		t.Errorf("stored = %+v, want the new client and secret", stored)
	}
	opened, err := authTestBox(t, 7).Open(stored.OAuthClientSecretEnc, mcpClientSecretAAD(stored.ID))
	if err != nil || string(opened) != "secret-2" {
		t.Errorf("client secret = %q, %v; want the new one", opened, err)
	}
}

func TestTestConnectionWithAHeaderChecksTheSecretBeforeDialling(t *testing.T) {
	repo := &serviceMCPRepo{}
	manager := &serviceMCPManager{}
	svc := authTestService(t, repo, manager, nil)
	ctx := mcpOperatorContext()

	if _, err := svc.TestMCPServer(ctx, types.MCPServerTestRequest{
		URL: "http://docs/mcp",
		Auth: &types.MCPServerAuthInput{
			Kind: types.MCPAuthHeader, HeaderName: "Authorization", HeaderValue: strPtr("Bearer x"),
		},
	}); err != nil {
		t.Fatalf("TestMCPServer: %v", err)
	}
	if len(manager.tested) != 1 || manager.tested[0].Auth != types.MCPAuthHeader ||
		manager.tested[0].HeaderName != "Authorization" || manager.tested[0].HeaderValue != "Bearer x" {
		t.Errorf("tested = %+v, want the header on the probe", manager.tested)
	}
	if _, err := svc.TestMCPServer(ctx, types.MCPServerTestRequest{
		URL:  "http://docs/mcp",
		Auth: &types.MCPServerAuthInput{Kind: types.MCPAuthOAuth, ClientID: "c"},
	}); err == nil || !strings.Contains(err.Error(), "Connect action") {
		t.Errorf("an OAuth test connection = %v, want a 400 naming Connect", err)
	}
	if _, err := svc.TestMCPServer(ctx, types.MCPServerTestRequest{
		URL: "http://docs/mcp",
		Auth: &types.MCPServerAuthInput{Kind: types.MCPAuthHeader, HeaderName: "Host",
			HeaderValue: strPtr("x")},
	}); err == nil {
		t.Error("a reserved test header = nil error, want a 400")
	}
}

func TestAFailedOAuthRefreshMarksTheServiceEntryAndKeepsTheRow(t *testing.T) {
	id := uuid.New()
	repo := &serviceMCPRepo{stored: []types.MCPServerRecord{{
		ID: id, Name: "docs", URL: "http://docs/mcp", Tools: []string{"a"},
		AuthKind: types.MCPAuthOAuth,
	}}}
	manager := &serviceMCPManager{}
	svc := authTestService(t, repo, manager, nil)
	ctx := mcpOperatorContext()
	if err := svc.MarkMCPOAuthNeedsReconnect(ctx, "docs", id, nil); err != nil {
		t.Fatalf("MarkMCPOAuthNeedsReconnect: %v", err)
	}
	if len(manager.failed) != 1 || manager.failed[0] != "docs:"+types.MCPFailureNeedsReconnect {
		t.Errorf("failed = %v, want the manager entry marked needs_reconnect", manager.failed)
	}
	if len(repo.stored) != 1 {
		t.Error("the server row was removed, want it kept for a reconnect")
	}
}
