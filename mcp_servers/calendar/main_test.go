package main

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/modelcontextprotocol/go-sdk/oauthex"
	"go.uber.org/zap"

	"github.com/phongnd2802/trelis/mcp_servers/internal/mockserver"
	"github.com/phongnd2802/trelis/mcp_servers/internal/mockserver/mockservertest"
)

const testRedirect = "http://127.0.0.1:1/oauth/mcp/callback"

// clock is a settable time source.
type clock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *clock) Now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.now }
func (c *clock) Add(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

// startCalendar serves the mock on a test server whose issuer is its own URL.
func startCalendar(t *testing.T, ttl time.Duration) (*httptest.Server, *authServer, *clock) {
	t.Helper()
	clk := &clock{now: time.Date(2026, 12, 3, 9, 0, 0, 0, time.UTC)}
	var as *authServer
	srv := httptest.NewUnstartedServer(nil)
	srv.Start()
	t.Cleanup(srv.Close)
	as = newAuthServer(zap.NewNop(), srv.URL, ttl, clk.Now)
	srv.Config.Handler = as.routes(mockserver.StreamableHandler(newServer(zap.NewNop(), newCalendar(clk.now))))
	return srv, as, clk
}

// consent plays the operator in a browser: it opens the consent page, clicks
// Approve and reads the code and state off the redirect.
func consent(ctx context.Context, authURL string) (*auth.AuthorizationResult, error) {
	noRedirect := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	page, err := noRedirect.Get(authURL)
	if err != nil {
		return nil, err
	}
	_ = page.Body.Close()
	if page.StatusCode != http.StatusOK {
		return nil, &url.Error{Op: "consent page", URL: authURL, Err: http.ErrNotSupported}
	}
	u, _ := url.Parse(authURL)
	form := u.Query()
	form.Set("decision", "approve")
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, u.Scheme+"://"+u.Host+"/authorize", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := noRedirect.Do(req)
	if err != nil {
		return nil, err
	}
	_ = resp.Body.Close()
	back, err := url.Parse(resp.Header.Get("Location"))
	if err != nil {
		return nil, err
	}
	return &auth.AuthorizationResult{Code: back.Query().Get("code"), State: back.Query().Get("state")}, nil
}

// TestTheSDKOAuthHandlerConnectsAsTrelisDoes registers with DCR, consents,
// exchanges the code with PKCE and calls both tools, using the go-sdk OAuth
// handler with the client metadata internal/mcpclient/oauth.go sends.
func TestTheSDKOAuthHandlerConnectsAsTrelisDoes(t *testing.T) {
	srv, _, _ := startCalendar(t, time.Hour)
	handler, err := auth.NewAuthorizationCodeHandler(&auth.AuthorizationCodeHandlerConfig{
		DynamicClientRegistrationConfig: &auth.DynamicClientRegistrationConfig{
			Metadata: &oauthex.ClientRegistrationMetadata{
				RedirectURIs:  []string{testRedirect},
				GrantTypes:    []string{"authorization_code", "refresh_token"},
				ResponseTypes: []string{"code"},
				ClientName:    "Trelis",
			},
		},
		RedirectURL: testRedirect,
		AuthorizationCodeFetcher: func(ctx context.Context, args *auth.AuthorizationArgs) (*auth.AuthorizationResult, error) {
			return consent(ctx, args.URL)
		},
	})
	if err != nil {
		t.Fatalf("new handler: %v", err)
	}
	c := mcp.NewClient(&mcp.Implementation{Name: "trelis-like", Version: "1"}, nil)
	cs, err := c.Connect(context.Background(), &mcp.StreamableClientTransport{
		Endpoint: srv.URL + "/mcp", OAuthHandler: handler, DisableStandaloneSSE: true,
	}, nil)
	if err != nil {
		t.Fatalf("connect through OAuth: %v", err)
	}
	t.Cleanup(func() { _ = cs.Close() })

	text, isError := mockservertest.Call(t, cs, "create_event",
		map[string]any{"title": "Demo", "date": "2026-12-05", "start": "10:00", "end": "10:30"})
	if isError {
		t.Fatalf("create_event failed: %s", text)
	}
	text, _ = mockservertest.Call(t, cs, "list_events", map[string]any{"date": "2026-12-05"})
	if !strings.Contains(text, "Demo") {
		t.Errorf("list_events = %q, want the new event", text)
	}
}

func TestTheMCPEndpointPointsAnAnonymousClientAtTheMetadata(t *testing.T) {
	srv, _, _ := startCalendar(t, time.Hour)
	resp, err := http.Post(srv.URL+"/mcp", "application/json", strings.NewReader(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized ||
		!strings.Contains(resp.Header.Get("WWW-Authenticate"), "/.well-known/oauth-protected-resource") {
		t.Fatalf("status %d, WWW-Authenticate %q", resp.StatusCode, resp.Header.Get("WWW-Authenticate"))
	}
}

// flow drives registration and consent by hand and returns what the token
// endpoint needs.
type flow struct {
	t        *testing.T
	base     string
	clientID string
	secret   string
	verifier string
}

func register(t *testing.T, base string) *flow {
	t.Helper()
	body := `{"redirect_uris":["` + testRedirect + `"]}`
	resp, err := http.Post(base+"/register", "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	var reg struct {
		ClientID   string `json:"client_id"`
		Secret     string `json:"client_secret"`
		AuthMethod string `json:"token_endpoint_auth_method"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&reg); err != nil || resp.StatusCode != http.StatusCreated {
		t.Fatalf("register: status %d, err %v", resp.StatusCode, err)
	}
	if reg.AuthMethod != "client_secret_basic" {
		t.Errorf("auth method = %q, want client_secret_basic for an omitted method (RFC 7591)", reg.AuthMethod)
	}
	return &flow{t: t, base: base, clientID: reg.ClientID, secret: reg.Secret, verifier: "v-" + strings.Repeat("x", 50)}
}

func (f *flow) code() string {
	f.t.Helper()
	sum := sha256.Sum256([]byte(f.verifier))
	q := url.Values{
		"response_type":         {"code"},
		"client_id":             {f.clientID},
		"redirect_uri":          {testRedirect},
		"state":                 {"st"},
		"code_challenge":        {base64.RawURLEncoding.EncodeToString(sum[:])},
		"code_challenge_method": {"S256"},
	}
	res, err := consent(context.Background(), f.base+"/authorize?"+q.Encode())
	if err != nil || res.Code == "" || res.State != "st" {
		f.t.Fatalf("consent: %+v, %v", res, err)
	}
	return res.Code
}

func (f *flow) token(form url.Values) (int, map[string]any) {
	f.t.Helper()
	req, _ := http.NewRequest(http.MethodPost, f.base+"/token", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.SetBasicAuth(f.clientID, f.secret)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		f.t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	var body map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&body)
	return resp.StatusCode, body
}

func (f *flow) exchange(code, verifier string) (int, map[string]any) {
	return f.token(url.Values{"grant_type": {"authorization_code"}, "code": {code},
		"redirect_uri": {testRedirect}, "code_verifier": {verifier}})
}

func TestACodeNeedsItsVerifierAndWorksOnce(t *testing.T) {
	srv, _, _ := startCalendar(t, time.Hour)
	f := register(t, srv.URL)

	code := f.code()
	if status, body := f.exchange(code, "wrong-verifier"); status != http.StatusBadRequest || body["error"] != "invalid_grant" {
		t.Errorf("wrong verifier: %d %v, want 400 invalid_grant", status, body)
	}
	if status, _ := f.exchange(code, f.verifier); status != http.StatusBadRequest {
		t.Errorf("a code reused after a failed exchange answered %d, want 400", status)
	}
	if status, body := f.exchange(f.code(), f.verifier); status != http.StatusOK || body["access_token"] == "" {
		t.Errorf("fresh code: %d %v, want tokens", status, body)
	}
}

func TestRefreshRotatesTheRefreshToken(t *testing.T) {
	srv, _, _ := startCalendar(t, time.Hour)
	f := register(t, srv.URL)
	_, first := f.exchange(f.code(), f.verifier)
	old, _ := first["refresh_token"].(string)

	status, second := f.token(url.Values{"grant_type": {"refresh_token"}, "refresh_token": {old}})
	if status != http.StatusOK || second["refresh_token"] == old {
		t.Fatalf("refresh: %d %v, want a new refresh token", status, second)
	}
	if status, _ := f.token(url.Values{"grant_type": {"refresh_token"}, "refresh_token": {old}}); status != http.StatusBadRequest {
		t.Errorf("the rotated-out refresh token answered %d, want 400", status)
	}
}

func TestAnExpiredAccessTokenIsRejected(t *testing.T) {
	srv, _, clk := startCalendar(t, time.Minute)
	f := register(t, srv.URL)
	_, tokens := f.exchange(f.code(), f.verifier)
	access, _ := tokens["access_token"].(string)

	call := func() *http.Response {
		req, _ := http.NewRequest(http.MethodPost, srv.URL+"/mcp", strings.NewReader(`{}`))
		req.Header.Set("Authorization", "Bearer "+access)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		return resp
	}
	if resp := call(); resp.StatusCode == http.StatusUnauthorized {
		t.Fatal("a live access token was rejected")
	}
	clk.Add(2 * time.Minute)
	resp := call()
	if resp.StatusCode != http.StatusUnauthorized || !strings.Contains(resp.Header.Get("WWW-Authenticate"), "invalid_token") {
		t.Errorf("expired token: status %d, WWW-Authenticate %q", resp.StatusCode, resp.Header.Get("WWW-Authenticate"))
	}
}

func TestThePreRegisteredClientSkipsRegistration(t *testing.T) {
	srv, as, _ := startCalendar(t, time.Hour)
	as.preRegister("trelis-demo", "demo-secret")
	f := &flow{t: t, base: srv.URL, clientID: "trelis-demo", secret: "demo-secret", verifier: "v-" + strings.Repeat("y", 50)}
	if status, body := f.exchange(f.code(), f.verifier); status != http.StatusOK {
		t.Fatalf("pre-registered client: %d %v", status, body)
	}
}
