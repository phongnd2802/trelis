package mcpclient

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/phongnd2802/trelis/internal/config"
	"github.com/phongnd2802/trelis/internal/types"
	"github.com/phongnd2802/trelis/internal/types/interfaces"
)

// oauthFixture is a fake authorization server and a fake protected MCP server
// for the OAuth tests. The MCP server answers 401 unless the request carries
// the access token the fixture last issued, so a call proves the header the
// SDK set.
type oauthFixture struct {
	// mcpURL is the protected MCP endpoint the transport dials.
	mcpURL string
	// asURL is the fake authorization server's origin.
	asURL string
	// tokenEndpoint is the fake authorization server's token endpoint.
	tokenEndpoint string

	mu sync.Mutex
	// expiresIn is the lifetime the token endpoint grants, in seconds.
	expiresIn int
	// validAccess is the only bearer token the MCP server accepts.
	validAccess string
	// codes maps an issued authorization code to the PKCE challenge and the
	// values the authorization URL carried.
	codes map[string]issuedCode
	// registrations counts the Dynamic Client Registration calls.
	registrations int
	// tokenRequests are the grant types the token endpoint saw, in order.
	tokenRequests []string
	// refuseRefresh makes every refresh_token grant answer invalid_grant.
	refuseRefresh bool
	// lastClient is the client id and secret the token endpoint saw.
	lastClientID, lastClientSecret string
}

// issuedCode is what the fake authorization server remembers for one consent.
type issuedCode struct {
	challenge   string
	clientID    string
	redirectURI string
	resource    string
}

// newOAuthFixture starts the fake authorization server and the protected MCP
// server. Both are closed when the test ends.
func newOAuthFixture(t *testing.T) *oauthFixture {
	t.Helper()
	f := &oauthFixture{codes: make(map[string]issuedCode), expiresIn: 3600}

	as := httptest.NewServer(http.HandlerFunc(f.serveAuthorizationServer))
	t.Cleanup(as.Close)
	f.asURL = as.URL
	f.tokenEndpoint = as.URL + "/token"

	mcpServer := newTestServer(t)
	addEchoTool(mcpServer, "lookup")
	streamable := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return mcpServer }, nil)

	mcpMux := http.NewServeMux()
	mcpMux.HandleFunc("/.well-known/oauth-protected-resource", func(w http.ResponseWriter, r *http.Request) {
		writeTestJSON(w, map[string]any{
			"resource":              "http://" + r.Host + "/mcp",
			"authorization_servers": []string{as.URL},
			"scopes_supported":      []string{"read"},
		})
	})
	mcpMux.Handle("/mcp", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		valid := r.Header.Get("Authorization") == "Bearer "+f.validAccess
		f.mu.Unlock()
		if !valid {
			w.Header().Set("WWW-Authenticate",
				fmt.Sprintf(`Bearer resource_metadata="%s/.well-known/oauth-protected-resource", scope="read"`, f.mcpBaseURL(r)))
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		streamable.ServeHTTP(w, r)
	}))
	mcp := httptest.NewServer(mcpMux)
	t.Cleanup(mcp.Close)
	f.mcpURL = mcp.URL + "/mcp"
	return f
}

// mcpBaseURL is the origin of the protected server, from the request Host.
func (f *oauthFixture) mcpBaseURL(r *http.Request) string {
	u, _ := url.Parse(f.mcpURL)
	return u.Scheme + "://" + r.Host
}

// serveAuthorizationServer answers the metadata, registration and token
// endpoints the SDK uses.
func (f *oauthFixture) serveAuthorizationServer(w http.ResponseWriter, r *http.Request) {
	issuer := "http://" + r.Host
	switch r.URL.Path {
	case "/.well-known/oauth-authorization-server":
		writeTestJSON(w, map[string]any{
			"issuer":                                issuer,
			"authorization_endpoint":                issuer + "/authorize",
			"token_endpoint":                        issuer + "/token",
			"registration_endpoint":                 issuer + "/register",
			"response_types_supported":              []string{"code"},
			"grant_types_supported":                 []string{"authorization_code", "refresh_token"},
			"token_endpoint_auth_methods_supported": []string{"client_secret_post"},
			"code_challenge_methods_supported":      []string{"S256"},
			"scopes_supported":                      []string{"read", "offline_access"},
		})
	case "/register":
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		f.mu.Lock()
		f.registrations++
		f.mu.Unlock()
		writeTestJSON(w, map[string]any{
			"client_id":                  "dcr-client",
			"client_secret":              "dcr-secret",
			"token_endpoint_auth_method": "client_secret_post",
		})
	case "/token":
		f.serveToken(w, r)
	default:
		http.NotFound(w, r)
	}
}

// serveToken issues the token for a consent or a refresh, verifying the PKCE
// verifier a consent recorded.
func (f *oauthFixture) serveToken(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	grant := r.Form.Get("grant_type")
	clientID, clientSecret := r.Form.Get("client_id"), r.Form.Get("client_secret")

	f.mu.Lock()
	f.tokenRequests = append(f.tokenRequests, grant)
	f.lastClientID, f.lastClientSecret = clientID, clientSecret
	refuse := f.refuseRefresh
	f.mu.Unlock()

	switch grant {
	case "authorization_code":
		f.mu.Lock()
		code, ok := f.codes[r.Form.Get("code")]
		delete(f.codes, r.Form.Get("code"))
		f.mu.Unlock()
		if !ok {
			writeOAuthError(w, "invalid_grant")
			return
		}
		if verifier := r.Form.Get("code_verifier"); !pkceMatches(verifier, code.challenge) {
			writeOAuthError(w, "invalid_grant")
			return
		}
		if r.Form.Get("resource") != code.resource {
			writeOAuthError(w, "invalid_target")
			return
		}
		f.mu.Lock()
		f.validAccess = "access-1"
		expiresIn := f.expiresIn
		f.mu.Unlock()
		writeTestJSON(w, map[string]any{
			"access_token":  "access-1",
			"refresh_token": "refresh-1",
			"token_type":    "Bearer",
			"expires_in":    expiresIn,
		})
	case "refresh_token":
		if refuse {
			writeOAuthError(w, "invalid_grant")
			return
		}
		f.mu.Lock()
		f.validAccess = "access-2"
		expiresIn := f.expiresIn
		f.mu.Unlock()
		writeTestJSON(w, map[string]any{
			"access_token":  "access-2",
			"refresh_token": "refresh-2",
			"token_type":    "Bearer",
			"expires_in":    expiresIn,
		})
	default:
		writeOAuthError(w, "unsupported_grant_type")
	}
}

// consent approves an authorization URL and returns the code the token
// endpoint will exchange. It checks the parts of the URL the flow must carry.
func (f *oauthFixture) consent(t *testing.T, rawURL string) string {
	t.Helper()
	u, err := url.Parse(rawURL)
	if err != nil {
		t.Fatalf("parse the authorization URL: %v", err)
	}
	query := u.Query()
	if got := query.Get("response_type"); got != "code" {
		t.Errorf("response_type = %q, want code", got)
	}
	if got := query.Get("code_challenge_method"); got != "S256" {
		t.Errorf("code_challenge_method = %q, want S256", got)
	}
	if got := query.Get("code_challenge"); got == "" {
		t.Error("code_challenge is empty, want PKCE")
	}
	if got := query.Get("resource"); got != f.mcpURL {
		t.Errorf("resource = %q, want the MCP endpoint %q", got, f.mcpURL)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	code := fmt.Sprintf("code-%d", len(f.codes)+1)
	f.codes[code] = issuedCode{
		challenge:   query.Get("code_challenge"),
		clientID:    query.Get("client_id"),
		redirectURI: query.Get("redirect_uri"),
		resource:    query.Get("resource"),
	}
	return code
}

// consentFetcher is the fetcher a test's "browser" uses: it approves the URL
// and returns its code and state.
func (f *oauthFixture) consentFetcher(t *testing.T) auth.AuthorizationCodeFetcher {
	return func(_ context.Context, args *auth.AuthorizationArgs) (*auth.AuthorizationResult, error) {
		code := f.consent(t, args.URL)
		u, _ := url.Parse(args.URL)
		return &auth.AuthorizationResult{Code: code, State: u.Query().Get("state")}, nil
	}
}

// noConsentFetcher is the fetcher a save or a tool call has: no browser can
// consent, so it fails with the fixed needs-reconnect sentinel.
func noConsentFetcher(context.Context, *auth.AuthorizationArgs) (*auth.AuthorizationResult, error) {
	return nil, ErrNeedsReconnect
}

// revokeAndRefuse makes the MCP server reject every token and the
// authorization server refuse every refresh.
func (f *oauthFixture) revokeAndRefuse() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.validAccess = ""
	f.refuseRefresh = true
}

// savedTokens is a fake MCPOAuthTokenStore that records what the token source
// persists and which servers it marks.
type savedTokens struct {
	mu          sync.Mutex
	saved       []types.MCPOAuthToken
	generations []int64
	marks       []string
	onMark      func(owner *types.MCPAuthOwner)
}

// SaveMCPOAuthToken records one token.
func (s *savedTokens) SaveMCPOAuthToken(_ context.Context, _ string, _ uuid.UUID,
	generation int64, token *types.MCPOAuthToken,
) error {
	token = &types.MCPOAuthToken{
		AccessToken: token.AccessToken, RefreshToken: token.RefreshToken,
		TokenType: token.TokenType, ExpiresAt: token.ExpiresAt, TokenURL: token.TokenURL,
		AuthStyle: token.AuthStyle, ClientID: token.ClientID,
		ClientSecret: token.ClientSecret, Scopes: slices.Clone(token.Scopes),
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.saved = append(s.saved, *token)
	s.generations = append(s.generations, generation)
	return nil
}

// MarkMCPOAuthNeedsReconnect records one refused server and forwards the owner
// so a test manager can apply its staleness rule.
func (s *savedTokens) MarkMCPOAuthNeedsReconnect(_ context.Context, name string, _ uuid.UUID,
	owner *types.MCPAuthOwner,
) error {
	s.mu.Lock()
	s.marks = append(s.marks, name)
	onMark := s.onMark
	s.mu.Unlock()
	if onMark != nil {
		onMark(owner)
	}
	return nil
}

var _ interfaces.MCPOAuthTokenStore = (*savedTokens)(nil)

// writeTestJSON writes one JSON body.
func writeTestJSON(w http.ResponseWriter, body any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(body)
}

// writeOAuthError writes one OAuth error body.
func writeOAuthError(w http.ResponseWriter, code string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusBadRequest)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": code})
}

// pkceMatches reports whether verifier hashes to challenge, as S256 requires.
func pkceMatches(verifier, challenge string) bool {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:]) == challenge
}

// oauthServerConfig is one oauth server entry for a Dial test.
func oauthServerConfig(t *testing.T, f *oauthFixture, handler auth.OAuthHandler) config.MCPServer {
	t.Helper()
	timeout := 5 * time.Second
	return config.MCPServer{
		Name:      "docs",
		Transport: config.MCPTransportHTTP,
		URL:       f.mcpURL,
		Tools:     []string{"lookup"},
		Timeout:   &timeout,
		Auth:      types.MCPAuthOAuth,
		OAuth:     handler,
	}
}

func TestOAuthConnectsThroughDiscoveryAndDynamicRegistration(t *testing.T) {
	f := newOAuthFixture(t)
	store := &savedTokens{}
	handler, err := NewOAuthHandler(OAuthHandlerOptions{
		Name:        "docs",
		ID:          [16]byte{1},
		Timeout:     5 * time.Second,
		RedirectURL: "https://trelis.example.com/oauth/mcp/callback",
		Fetcher:     f.consentFetcher(t),
		Store:       store,
		LogContext:  context.Background(),
	})
	if err != nil {
		t.Fatalf("NewOAuthHandler: %v", err)
	}

	session, err := Dial(context.Background(), oauthServerConfig(t, f, handler))
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	t.Cleanup(func() { _ = session.Close() })

	tools := session.Tools()
	if len(tools) != 1 || tools[0].Name() != "docs__lookup" {
		t.Fatalf("tools = %+v, want docs__lookup", tools)
	}
	if _, err := tools[0].Call(context.Background(), types.AgentToolCall{
		Arguments: json.RawMessage(`{}`),
	}); err != nil {
		t.Errorf("Call: %v, want the bearer token on the request", err)
	}

	f.mu.Lock()
	registrations := f.registrations
	f.mu.Unlock()
	if registrations != 1 {
		t.Errorf("registrations = %d, want one dynamic registration", registrations)
	}
	store.mu.Lock()
	defer store.mu.Unlock()
	if len(store.saved) != 1 {
		t.Fatalf("saved tokens = %d, want one", len(store.saved))
	}
	saved := store.saved[0]
	if saved.AccessToken != "access-1" || saved.RefreshToken != "refresh-1" ||
		saved.ClientID != "dcr-client" || saved.ClientSecret != "dcr-secret" ||
		saved.TokenURL != f.tokenEndpoint || saved.AuthStyle != 1 {
		t.Errorf("saved token = %+v, want the DCR client and token", saved)
	}
}

func TestOAuthUsesAPreRegisteredClient(t *testing.T) {
	f := newOAuthFixture(t)
	store := &savedTokens{}
	handler, err := NewOAuthHandler(OAuthHandlerOptions{
		Name:        "docs",
		ID:          [16]byte{2},
		Timeout:     5 * time.Second,
		RedirectURL: "https://trelis.example.com/oauth/mcp/callback",
		Credentials: OAuthCredentials{ClientID: "ops-client", ClientSecret: "ops-secret"},
		Fetcher:     f.consentFetcher(t),
		Store:       store,
		LogContext:  context.Background(),
	})
	if err != nil {
		t.Fatalf("NewOAuthHandler: %v", err)
	}
	session, err := Dial(context.Background(), oauthServerConfig(t, f, handler))
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	t.Cleanup(func() { _ = session.Close() })

	f.mu.Lock()
	registrations, clientID, clientSecret := f.registrations, f.lastClientID, f.lastClientSecret
	f.mu.Unlock()
	if registrations != 0 {
		t.Errorf("registrations = %d, want none for a pre-registered client", registrations)
	}
	if clientID != "ops-client" || clientSecret != "ops-secret" {
		t.Errorf("token client = %q/%q, want the pre-registered one", clientID, clientSecret)
	}
	store.mu.Lock()
	defer store.mu.Unlock()
	if len(store.saved) != 1 || store.saved[0].ClientID != "ops-client" ||
		store.saved[0].ClientSecret != "ops-secret" {
		t.Errorf("saved tokens = %+v, want the pre-registered client", store.saved)
	}
}

func TestOAuthRefreshesAnExpiredTokenAndPersistsIt(t *testing.T) {
	f := newOAuthFixture(t)
	f.validAccess = "access-0"
	store := &savedTokens{}
	expired := time.Now().Add(-time.Minute)
	handler, err := NewOAuthHandler(OAuthHandlerOptions{
		Name:        "docs",
		ID:          [16]byte{3},
		Timeout:     5 * time.Second,
		RedirectURL: "https://trelis.example.com/oauth/mcp/callback",
		Credentials: OAuthCredentials{
			HasToken: true,
			Token: &types.MCPOAuthToken{
				AccessToken:  "access-0",
				RefreshToken: "refresh-0",
				TokenType:    "Bearer",
				ExpiresAt:    &expired,
				TokenURL:     f.tokenEndpoint,
				AuthStyle:    1,
				ClientID:     "ops-client",
				ClientSecret: "ops-secret",
				Scopes:       []string{"read", "offline_access"},
			},
		},
		Fetcher:    noConsentFetcher,
		Store:      store,
		LogContext: context.Background(),
	})
	if err != nil {
		t.Fatalf("NewOAuthHandler: %v", err)
	}

	session, err := Dial(context.Background(), oauthServerConfig(t, f, handler))
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	t.Cleanup(func() { _ = session.Close() })
	if _, err := session.Tools()[0].Call(context.Background(), types.AgentToolCall{
		Arguments: json.RawMessage(`{}`),
	}); err != nil {
		t.Errorf("Call: %v, want the refreshed token on the request", err)
	}

	f.mu.Lock()
	grants := append([]string(nil), f.tokenRequests...)
	f.mu.Unlock()
	if len(grants) == 0 || grants[0] != "refresh_token" {
		t.Fatalf("token grants = %v, want a refresh first", grants)
	}
	store.mu.Lock()
	defer store.mu.Unlock()
	if len(store.saved) != 1 || store.saved[0].AccessToken != "access-2" ||
		store.saved[0].RefreshToken != "refresh-2" {
		t.Errorf("saved tokens = %+v, want the refreshed access and refresh token", store.saved)
	}
}

func TestOAuthRefusedRefreshMarksTheServerAndDropsItsTools(t *testing.T) {
	f := newOAuthFixture(t)
	store := &savedTokens{}
	short := time.Second
	handler, err := NewOAuthHandler(OAuthHandlerOptions{
		Name:        "docs",
		ID:          [16]byte{4},
		Timeout:     5 * time.Second,
		RedirectURL: "https://trelis.example.com/oauth/mcp/callback",
		Fetcher:     f.consentFetcher(t),
		Store:       store,
		LogContext:  context.Background(),
	})
	if err != nil {
		t.Fatalf("NewOAuthHandler: %v", err)
	}
	server := oauthServerConfig(t, f, handler)
	server.Timeout = &short

	// The manager's store marks the entry, as the service does: the refused
	// token must leave the next snapshot.
	f.mu.Lock()
	f.expiresIn = 1
	f.mu.Unlock()
	manager := newManager(Dial)
	t.Cleanup(manager.Close)
	store.onMark = func(owner *types.MCPAuthOwner) {
		manager.Fail(context.Background(), "docs", types.MCPFailureNeedsReconnect, owner)
	}
	if status := manager.Apply(context.Background(), server); !status.Connected {
		t.Fatalf("Apply = %+v, want connected", status)
	}
	tools, release := manager.Snapshot()
	if len(tools) != 1 {
		t.Fatalf("snapshot = %+v, want the server's tool", tools)
	}

	// Let the one-second token expire, then make the server reject it and the
	// refresh refuse it.
	time.Sleep(1500 * time.Millisecond)
	f.revokeAndRefuse()
	if _, err := tools[0].Call(context.Background(), types.AgentToolCall{
		Arguments: json.RawMessage(`{}`),
	}); err == nil {
		t.Fatal("Call = nil error, want the refused refresh to fail it")
	}
	release()

	store.mu.Lock()
	marks := len(store.marks)
	store.mu.Unlock()
	if marks == 0 {
		t.Error("the token source did not mark the server needs_reconnect")
	}
	next, nextRelease := manager.Snapshot()
	nextRelease()
	if len(next) != 0 {
		t.Errorf("snapshot after the refused refresh = %+v, want no tool", next)
	}
	if status := manager.Statuses()["docs"]; status.Connected || status.Failure == nil ||
		status.Failure.Cause != types.MCPFailureNeedsReconnect {
		t.Errorf("status = %+v, want needs_reconnect", status)
	}
}

func TestOAuthRejectsAStateMismatch(t *testing.T) {
	f := newOAuthFixture(t)
	store := &savedTokens{}
	handler, err := NewOAuthHandler(OAuthHandlerOptions{
		Name:        "docs",
		ID:          [16]byte{5},
		Timeout:     5 * time.Second,
		RedirectURL: "https://trelis.example.com/oauth/mcp/callback",
		Fetcher: func(_ context.Context, args *auth.AuthorizationArgs) (*auth.AuthorizationResult, error) {
			code := f.consent(t, args.URL)
			// A fetcher that returns another state must not complete the flow.
			return &auth.AuthorizationResult{Code: code, State: "not-the-state"}, nil
		},
		Store:      store,
		LogContext: context.Background(),
	})
	if err != nil {
		t.Fatalf("NewOAuthHandler: %v", err)
	}
	if _, err := Dial(context.Background(), oauthServerConfig(t, f, handler)); err == nil {
		t.Fatal("Dial with a mismatched state = nil error, want a rejection")
	}
	store.mu.Lock()
	defer store.mu.Unlock()
	if len(store.saved) != 0 {
		t.Errorf("saved tokens = %+v, want none after a mismatched state", store.saved)
	}
}

func TestOAuthWithoutConsentFailsFastAndClassified(t *testing.T) {
	cases := []struct {
		name  string
		creds OAuthCredentials
		cause string
	}{
		{"never connected", OAuthCredentials{}, CauseNotConnected},
		{"stored token refused", OAuthCredentials{HasToken: true}, CauseNeedsReconnect},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newOAuthFixture(t)
			handler, err := NewOAuthHandler(OAuthHandlerOptions{
				Name:        "docs",
				ID:          [16]byte{6},
				Timeout:     5 * time.Second,
				RedirectURL: "https://trelis.example.com/oauth/mcp/callback",
				Credentials: tc.creds,
				Fetcher: func(context.Context, *auth.AuthorizationArgs) (*auth.AuthorizationResult, error) {
					// The service's non-interactive fetcher: no browser, so a
					// first connection is not_connected and a refused token
					// needs_reconnect.
					if tc.creds.HasToken {
						return nil, ErrNeedsReconnect
					}
					return nil, ErrNotConnected
				},
				Store:      &savedTokens{},
				LogContext: context.Background(),
			})
			if err != nil {
				t.Fatalf("NewOAuthHandler: %v", err)
			}
			_, err = Dial(context.Background(), oauthServerConfig(t, f, handler))
			if err == nil {
				t.Fatalf("Dial = nil error, want the fast non-interactive failure")
			}
			if failure := Classify(err); failure.Cause != tc.cause {
				t.Errorf("Classify = %+v, want cause %q", failure, tc.cause)
			}
		})
	}
}

func TestARefusedRefreshDoesNotDeadlockAClosedSession(t *testing.T) {
	f := newOAuthFixture(t)
	store := &savedTokens{}
	var fetches atomic.Int32
	fetcher := func(ctx context.Context, args *auth.AuthorizationArgs) (*auth.AuthorizationResult, error) {
		if fetches.Add(1) > 1 {
			return nil, ErrNeedsReconnect
		}
		return f.consentFetcher(t)(ctx, args)
	}
	handler, err := NewOAuthHandler(OAuthHandlerOptions{
		Name:        "docs",
		ID:          [16]byte{7},
		Timeout:     5 * time.Second,
		RedirectURL: "https://trelis.example.com/oauth/mcp/callback",
		Fetcher:     fetcher,
		Store:       store,
		LogContext:  context.Background(),
	})
	if err != nil {
		t.Fatalf("NewOAuthHandler: %v", err)
	}
	manager := newManager(Dial)
	t.Cleanup(manager.Close)
	store.onMark = func(owner *types.MCPAuthOwner) {
		manager.Fail(context.Background(), "docs", types.MCPFailureNeedsReconnect, owner)
	}
	closed := make(chan struct{}, 1)
	manager.endSession = func(_ context.Context, session *Session) {
		_ = session.Close()
		select {
		case closed <- struct{}{}:
		default:
		}
	}

	f.mu.Lock()
	f.expiresIn = 1
	f.mu.Unlock()
	if status := manager.Apply(context.Background(), oauthServerConfig(t, f, handler)); !status.Connected {
		t.Fatalf("Apply = %+v, want connected", status)
	}
	// A released snapshot leaves no reference on the session, which is the
	// standalone-SSE situation the SDK can hit while holding its lock.
	tools, release := manager.Snapshot()
	release()
	if len(tools) != 1 {
		t.Fatalf("snapshot = %+v, want the server's tool", tools)
	}
	time.Sleep(1500 * time.Millisecond)
	f.revokeAndRefuse()

	done := make(chan error, 1)
	go func() {
		_, err := tools[0].Call(context.Background(), types.AgentToolCall{
			Arguments: json.RawMessage(`{}`),
		})
		done <- err
	}()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("Call = nil error, want the refused refresh to fail it")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the call did not return: Token() deadlocked inside the session lock")
	}
	select {
	case <-closed:
	case <-time.After(2 * time.Second):
		t.Fatal("the refused session was not closed after the call returned")
	}
}

func TestAStaleOAuthFailureKeepsTheNewEntry(t *testing.T) {
	f := newOAuthFixture(t)
	store := &savedTokens{}
	first, err := NewOAuthHandler(OAuthHandlerOptions{
		Name: "docs", ID: [16]byte{8}, Timeout: 5 * time.Second,
		RedirectURL: "https://trelis.example.com/oauth/mcp/callback",
		Fetcher:     f.consentFetcher(t), Store: store, LogContext: context.Background(),
	})
	if err != nil {
		t.Fatalf("NewOAuthHandler(first): %v", err)
	}
	second, err := NewOAuthHandler(OAuthHandlerOptions{
		Name: "docs", ID: [16]byte{8}, Timeout: 5 * time.Second,
		RedirectURL: "https://trelis.example.com/oauth/mcp/callback",
		Fetcher:     f.consentFetcher(t), Store: store, LogContext: context.Background(),
	})
	if err != nil {
		t.Fatalf("NewOAuthHandler(second): %v", err)
	}
	manager := newManager(Dial)
	t.Cleanup(manager.Close)
	store.onMark = func(owner *types.MCPAuthOwner) {
		manager.Fail(context.Background(), "docs", types.MCPFailureNeedsReconnect, owner)
	}
	f.mu.Lock()
	f.expiresIn = 1
	f.mu.Unlock()

	if status := manager.Apply(context.Background(), oauthServerConfig(t, f, first)); !status.Connected {
		t.Fatalf("Apply(first) = %+v, want connected", status)
	}
	held, releaseHeld := manager.Snapshot()
	if len(held) != 1 {
		t.Fatalf("first snapshot = %+v, want the first session's tool", held)
	}
	if status := manager.Apply(context.Background(), oauthServerConfig(t, f, second)); !status.Connected {
		t.Fatalf("Apply(second) = %+v, want connected", status)
	}

	// The first session's one-second token expires, and its refresh is
	// refused. Its failure must not fail the entry that replaced it.
	time.Sleep(1500 * time.Millisecond)
	f.mu.Lock()
	f.refuseRefresh = true
	f.mu.Unlock()
	_, _ = held[0].Call(context.Background(), types.AgentToolCall{
		Arguments: json.RawMessage(`{}`),
	})
	deadline := time.Now().Add(2 * time.Second)
	for {
		store.mu.Lock()
		marked := len(store.marks) > 0
		store.mu.Unlock()
		if marked {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the first session's refused refresh was never reported")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if status := manager.Statuses()["docs"]; !status.Connected {
		t.Errorf("status = %+v, want the newer session still connected", status)
	}
	next, releaseNext := manager.Snapshot()
	defer releaseNext()
	if len(next) != 1 {
		t.Errorf("snapshot = %+v, want the newer session's tool", next)
	}
	releaseHeld()
}

func TestATransientRefreshFailureDoesNotMark(t *testing.T) {
	f := newOAuthFixture(t)
	store := &savedTokens{}
	expired := time.Now().Add(-time.Minute)
	handler, err := NewOAuthHandler(OAuthHandlerOptions{
		Name: "docs", ID: [16]byte{9}, Timeout: 300 * time.Millisecond,
		RedirectURL: "https://trelis.example.com/oauth/mcp/callback",
		Credentials: OAuthCredentials{
			HasToken: true,
			Token: &types.MCPOAuthToken{
				AccessToken: "stale", RefreshToken: "refresh",
				ExpiresAt: &expired, TokenURL: "http://127.0.0.1:1/token",
				AuthStyle: 1, ClientID: "client-1",
			},
		},
		Fetcher: noConsentFetcher, Store: store, LogContext: context.Background(),
	})
	if err != nil {
		t.Fatalf("NewOAuthHandler: %v", err)
	}
	if _, err := Dial(context.Background(), oauthServerConfig(t, f, handler)); err == nil {
		t.Fatal("Dial = nil error, want the unreachable token endpoint to fail the call")
	}
	store.mu.Lock()
	defer store.mu.Unlock()
	if len(store.marks) != 0 {
		t.Errorf("marks = %v, want a network failure not to mark the server", store.marks)
	}
}

func TestOAuthCredentialsRedactTheirSecrets(t *testing.T) {
	const marker = "credentials-marker-3c8e"
	rendered := fmt.Sprintf("%v", OAuthCredentials{
		ClientID:     "client-1",
		ClientSecret: marker,
		Token:        &types.MCPOAuthToken{AccessToken: marker, RefreshToken: marker},
	})
	if strings.Contains(rendered, marker) {
		t.Errorf("rendered credentials = %q, want the secrets left out", rendered)
	}
}
