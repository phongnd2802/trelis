//go:build integration

package integration

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/phongnd2802/trelis/internal/models/modeltest"
)

// tokenEndpointBodyMarker is the text a failing token endpoint returns, which
// must never reach a log.
const tokenEndpointBodyMarker = "integration-token-body-marker-5c1e"

// integrationSecretKey is a valid TRELIS_SECRET_KEY for the auth tests.
func integrationSecretKey() string {
	return base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{7}, 32))
}

// answerWithToolApproval runs one Agent Answer and approves every Tool
// Approval it events, so an External Tool call completes.
func answerWithToolApproval(t *testing.T, tr *trelis, key, question string) {
	t.Helper()
	resp := tr.streamAnswer(t, context.Background(), key, map[string]any{
		"query": question, "mode": "agent",
	})
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("POST /answer = %d %s, want 200", resp.StatusCode, body)
	}
	reader := bufio.NewReader(resp.Body)
	for {
		frame, err := readAnswerStreamFrame(reader)
		if errors.Is(err, io.EOF) {
			return
		}
		if err != nil {
			t.Fatalf("read the answer stream: %v", err)
		}
		if frame.Event != "tool_approval" {
			continue
		}
		payload := decodeFrame[toolApprovalEventPayload](t, frame)
		approval := tr.resolveToolApproval(t, key, payload.ApprovalID, `{"decision":"approve"}`)
		if approval.StatusCode != http.StatusOK {
			body, _ := io.ReadAll(approval.Body)
			t.Fatalf("POST /tool-approvals/%s = %d %s, want 200",
				payload.ApprovalID, approval.StatusCode, body)
		}
		_ = approval.Body.Close()
	}
}

// waitForMCPServer polls GET /mcp-servers until name has status want.
func waitForMCPServer(t *testing.T, tr *trelis, key, name, want string) mcpServerView {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		rec := tr.get(t, "/mcp-servers", key)
		var list mcpServerListEnvelope
		err := json.NewDecoder(rec.Body).Decode(&list)
		_ = rec.Body.Close()
		if err != nil {
			t.Fatalf("decode the server list: %v", err)
		}
		for _, item := range list.Data {
			if item.Name == name && item.Status == want {
				return item
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("MCP server %q never reached %q; last list: %+v", name, want, list.Data)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// TestAStoredHeaderServerCarriesItsHeaderToTheToolCall is the end-to-end case
// for a static header: the API stores one with a write-only value, the server
// only answers with that header, and the next Agent Answer's External Tool call
// carries it.
func TestAStoredHeaderServerCarriesItsHeaderToTheToolCall(t *testing.T) {
	const (
		secret     = "Bearer integration-header-3b7e"
		header     = "Authorization"
		serverName = "docs"
		toolName   = "lookup"
	)
	recorder := &mcpCallRecorder{}
	streamable := mcpTestHandler(t, recorder)
	httpServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get(header) != secret {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		streamable.ServeHTTP(w, r)
	}))
	t.Cleanup(httpServer.Close)

	tr := startWith(t, "TRELIS_SECRET_KEY="+integrationSecretKey())
	root := tr.operatorKey(t, "root")

	created := tr.post(t, "/mcp-servers", root, map[string]any{
		"name": serverName, "url": httpServer.URL + "/mcp", "tools": []string{toolName},
		"auth": map[string]any{
			"kind": "header", "header_name": header, "header_value": secret,
		},
	})
	body := readBody(t, created)
	if created.StatusCode != http.StatusCreated {
		t.Fatalf("POST /mcp-servers = %d %s, want 201", created.StatusCode, body)
	}
	if strings.Contains(string(body), secret) {
		t.Errorf("create body = %s, want the secret left out", body)
	}
	var envelope mcpServerEnvelope
	if err := json.Unmarshal(body, &envelope); err != nil {
		t.Fatalf("decode the created server: %v", err)
	}
	item := envelope.Data
	if item.Status != "connected" || item.Auth.Kind != "header" ||
		item.Auth.HeaderName != header || !item.Auth.HeaderValueSet {
		t.Errorf("created server = %+v, want a connected header server with the value set", item)
	}

	listed := tr.get(t, "/mcp-servers", root)
	listBody := readBody(t, listed)
	if strings.Contains(string(listBody), secret) {
		t.Errorf("list body = %s, want the secret left out", listBody)
	}
	var list mcpServerListEnvelope
	if err := json.Unmarshal(listBody, &list); err != nil {
		t.Fatalf("decode the server list: %v", err)
	}
	if len(list.Data) != 1 || !list.Data[0].Auth.HeaderValueSet {
		t.Errorf("list = %+v, want the header marked set", list.Data)
	}

	// The next Agent Answer's tool call only succeeds with the header, which
	// the fake server checks on every request.
	alice := tr.principalKey(t, "alice")
	tr.provider.Script(modeltest.HasTool(serverName+"__"+toolName),
		modeltest.Call(serverName+"__"+toolName, `{"code":"ABCD"}`),
		modeltest.Text("Mã tra cứu là ABCD."))
	answerWithToolApproval(t, tr, alice, "Mã tra cứu là gì?")

	calls := recorder.recorded()
	if len(calls) != 1 || calls[0].name != toolName {
		t.Errorf("server calls = %+v, want one lookup", calls)
	}
	if strings.Contains(tr.logs.String(), secret) {
		t.Errorf("Trelis logged the static header value")
	}
}

// integrationOAuth is a fake authorization server and a fake protected MCP
// server for the OAuth integration case.
type integrationOAuth struct {
	mcpURL string
	asURL  string

	mu            sync.Mutex
	validToken    string
	code          string
	challenge     string
	resource      string
	clientID      string
	registered    int
	expiresIn     int
	refuseRefresh bool
	// refuseCode makes the authorization_code exchange fail with a body that
	// carries the marker; it has no OAuth error code, so the SDK's error text
	// includes the body.
	refuseCode bool
}

// newIntegrationOAuth starts both fakes and returns the protected endpoint.
func newIntegrationOAuth(t *testing.T, recorder *mcpCallRecorder) *integrationOAuth {
	t.Helper()
	f := &integrationOAuth{expiresIn: 3600}
	as := httptest.NewServer(http.HandlerFunc(f.serveAuthorizationServer))
	t.Cleanup(as.Close)
	f.asURL = as.URL

	streamable := mcpTestHandler(t, recorder)
	mux := http.NewServeMux()
	mux.HandleFunc("/.well-known/oauth-protected-resource", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"resource":              "http://" + r.Host + "/mcp",
			"authorization_servers": []string{f.asURL},
			"scopes_supported":      []string{"read"},
		})
	})
	mux.Handle("/mcp", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		valid := r.Header.Get("Authorization") == "Bearer "+f.validToken
		f.mu.Unlock()
		if !valid {
			w.Header().Set("WWW-Authenticate",
				fmt.Sprintf(`Bearer resource_metadata="%s/.well-known/oauth-protected-resource", scope="read"`,
					"http://"+r.Host))
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		streamable.ServeHTTP(w, r)
	}))
	mcpServer := httptest.NewServer(mux)
	t.Cleanup(mcpServer.Close)
	f.mcpURL = mcpServer.URL + "/mcp"
	return f
}

// serveAuthorizationServer answers the metadata, registration and token
// endpoints.
func (f *integrationOAuth) serveAuthorizationServer(w http.ResponseWriter, r *http.Request) {
	switch r.URL.Path {
	case "/.well-known/oauth-authorization-server":
		writeIntegrationJSON(w, map[string]any{
			"issuer":                                f.asURL,
			"authorization_endpoint":                f.asURL + "/authorize",
			"token_endpoint":                        f.asURL + "/token",
			"registration_endpoint":                 f.asURL + "/register",
			"response_types_supported":              []string{"code"},
			"grant_types_supported":                 []string{"authorization_code", "refresh_token"},
			"token_endpoint_auth_methods_supported": []string{"client_secret_post"},
			"code_challenge_methods_supported":      []string{"S256"},
			"scopes_supported":                      []string{"read", "offline_access"},
		})
	case "/register":
		f.mu.Lock()
		f.registered++
		f.mu.Unlock()
		writeIntegrationJSON(w, map[string]any{
			"client_id":                  "integration-dcr",
			"client_secret":              "integration-dcr-secret",
			"token_endpoint_auth_method": "client_secret_post",
		})
	case "/token":
		_ = r.ParseForm()
		f.mu.Lock()
		code, challenge, resource := f.code, f.challenge, f.resource
		expiresIn, refuseRefresh, refuseCode := f.expiresIn, f.refuseRefresh, f.refuseCode
		f.mu.Unlock()
		switch r.Form.Get("grant_type") {
		case "authorization_code":
			if refuseCode {
				writeIntegrationJSONStatus(w, http.StatusInternalServerError,
					map[string]string{"detail": tokenEndpointBodyMarker})
				return
			}
			if r.Form.Get("code") != code || r.Form.Get("resource") != resource ||
				!integrationPKCE(r.Form.Get("code_verifier"), challenge) {
				writeIntegrationJSONStatus(w, http.StatusBadRequest, map[string]string{"error": "invalid_grant"})
				return
			}
			f.mu.Lock()
			f.validToken = "integration-access"
			f.mu.Unlock()
			writeIntegrationJSON(w, map[string]any{
				"access_token":  "integration-access",
				"refresh_token": "integration-refresh",
				"token_type":    "Bearer",
				"expires_in":    expiresIn,
			})
		case "refresh_token":
			if refuseRefresh {
				writeIntegrationJSONStatus(w, http.StatusBadRequest, map[string]string{"error": "invalid_grant"})
				return
			}
			f.mu.Lock()
			f.validToken = "integration-access-2"
			f.mu.Unlock()
			writeIntegrationJSON(w, map[string]any{
				"access_token":  "integration-access-2",
				"refresh_token": "integration-refresh-2",
				"token_type":    "Bearer",
				"expires_in":    expiresIn,
			})
		default:
			writeIntegrationJSONStatus(w, http.StatusBadRequest, map[string]string{"error": "unsupported_grant_type"})
		}
	default:
		http.NotFound(w, r)
	}
}

// issueCode plays the browser's consent: it checks the authorization URL and
// returns the code and state the callback must carry.
func (f *integrationOAuth) issueCode(t *testing.T, rawURL string) (code, state string) {
	t.Helper()
	u, err := url.Parse(rawURL)
	if err != nil {
		t.Fatalf("parse the authorization URL: %v", err)
	}
	q := u.Query()
	if q.Get("code_challenge") == "" || q.Get("code_challenge_method") != "S256" {
		t.Errorf("authorization URL = %s, want PKCE S256", rawURL)
	}
	if q.Get("resource") != f.mcpURL {
		t.Errorf("resource = %q, want the MCP endpoint %q", q.Get("resource"), f.mcpURL)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.code = "integration-code"
	f.challenge = q.Get("code_challenge")
	f.resource = q.Get("resource")
	f.clientID = q.Get("client_id")
	return f.code, q.Get("state")
}

func writeIntegrationJSON(w http.ResponseWriter, body any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(body)
}

func writeIntegrationJSONStatus(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

func integrationPKCE(verifier, challenge string) bool {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:]) == challenge
}

// completeOAuthConnect starts Connect, consents in the fake authorization
// server, delivers the callback and returns the list item once it is
// connected, with the code and state the login assertions use.
func completeOAuthConnect(t *testing.T, tr *trelis, root, serverName string,
	fake *integrationOAuth,
) (mcpServerView, string, string) {
	t.Helper()
	connect := tr.post(t, "/mcp-servers/"+serverName+"/oauth/connect", root, nil)
	connectBody := readBody(t, connect)
	if connect.StatusCode != http.StatusOK {
		t.Fatalf("POST connect = %d %s, want 200", connect.StatusCode, connectBody)
	}
	var envelope struct {
		Data struct {
			AuthorizationURL string `json:"authorization_url"`
			Status           string `json:"status"`
		} `json:"data"`
	}
	if err := json.Unmarshal(connectBody, &envelope); err != nil {
		t.Fatalf("decode the connect response: %v", err)
	}
	if envelope.Data.AuthorizationURL == "" {
		t.Fatalf("connect = %s, want an authorization URL", connectBody)
	}

	code, state := fake.issueCode(t, envelope.Data.AuthorizationURL)
	callback := tr.get(t, "/oauth/mcp/callback?code="+url.QueryEscape(code)+
		"&state="+url.QueryEscape(state), "")
	callbackBody := readBody(t, callback)
	if callback.StatusCode != http.StatusOK {
		t.Fatalf("GET the callback = %d %s, want the success page", callback.StatusCode, callbackBody)
	}
	if !strings.Contains(string(callbackBody), "The MCP server is connected.") {
		t.Errorf("callback page = %s, want the success text", callbackBody)
	}
	return waitForMCPServer(t, tr, root, serverName, "connected"), code, state
}

// TestAnOperatorConnectsAnOAuthServerAndItsToolIsOffered is the end-to-end
// case for MCP Authorization: an operator stores an OAuth server, connects it
// through discovery and Dynamic Client Registration, consents in the public
// callback, and the next Agent Answer calls its tool with the bearer token.
func TestAnOperatorConnectsAnOAuthServerAndItsToolIsOffered(t *testing.T) {
	const (
		serverName = "oauth"
		toolName   = "lookup"
		agentTool  = serverName + "__" + toolName
	)
	recorder := &mcpCallRecorder{}
	fake := newIntegrationOAuth(t, recorder)
	tr := startWith(t,
		"TRELIS_SECRET_KEY="+integrationSecretKey(),
		"TRELIS_SERVER_PUBLIC_URL=http://trelis.example.com")
	root := tr.operatorKey(t, "root")

	created := tr.post(t, "/mcp-servers", root, map[string]any{
		"name": serverName, "url": fake.mcpURL, "tools": []string{toolName},
		"auth": map[string]any{"kind": "oauth"},
	})
	body := readBody(t, created)
	if created.StatusCode != http.StatusCreated {
		t.Fatalf("POST /mcp-servers = %d %s, want 201", created.StatusCode, body)
	}
	var envelope mcpServerEnvelope
	if err := json.Unmarshal(body, &envelope); err != nil {
		t.Fatalf("decode the created server: %v", err)
	}
	if envelope.Data.Status != "not_connected" || envelope.Data.Auth.Kind != "oauth" ||
		envelope.Data.Auth.OAuthConnected {
		t.Errorf("created server = %+v, want a not-connected oauth server", envelope.Data)
	}

	item, code, state := completeOAuthConnect(t, tr, root, serverName, fake)
	defer func() {
		logs := tr.logs.String()
		for _, secret := range []string{code, state, "integration-access", "integration-refresh",
			"integration-dcr-secret"} {
			if strings.Contains(logs, secret) {
				t.Errorf("Trelis logged the OAuth value %q", secret)
			}
		}
	}()

	if !item.Auth.OAuthConnected {
		t.Errorf("server = %+v, want oauth_connected", item)
	}

	alice := tr.principalKey(t, "alice")
	tr.provider.Script(modeltest.HasTool(agentTool),
		modeltest.Call(agentTool, `{"code":"ABCD"}`),
		modeltest.Text("Mã tra cứu là ABCD."))
	answerWithToolApproval(t, tr, alice, "Mã tra cứu là gì?")

	calls := recorder.recorded()
	if len(calls) != 1 || calls[0].name != toolName {
		t.Errorf("server calls = %+v, want one lookup with the bearer token", calls)
	}
	fake.mu.Lock()
	registered := fake.registered
	fake.mu.Unlock()
	if registered == 0 {
		t.Error("no Dynamic Client Registration reached the authorization server")
	}
}

func TestTheOAuthCallbackPageIsGenericForABadState(t *testing.T) {
	tr := startWith(t)
	const marker = "unknown-state-7e4b"
	callback := tr.get(t, "/oauth/mcp/callback?state="+marker+"&code=x", "")
	body := readBody(t, callback)
	if callback.StatusCode != http.StatusBadRequest {
		t.Fatalf("GET the callback with an unknown state = %d %s, want the generic 400",
			callback.StatusCode, body)
	}
	if !strings.Contains(string(body), "The connection could not be completed.") {
		t.Errorf("page = %s, want the one generic failure text", body)
	}
	if strings.Contains(string(body), marker) {
		t.Errorf("page = %s, want the state left out", body)
	}
	if got := callback.Header.Get("Cache-Control"); got != "no-store" {
		t.Errorf("Cache-Control = %q, want no-store", got)
	}
	if got := callback.Header.Get("Referrer-Policy"); got != "no-referrer" {
		t.Errorf("Referrer-Policy = %q, want no-referrer", got)
	}
}

// TestARefusedRefreshLeavesTheOAuthServerNeedsReconnect is the end-to-end case
// for a token the authorization server refuses to refresh: the server reads
// needs_reconnect and its tool is gone from the next Agent Answer.
func TestARefusedRefreshLeavesTheOAuthServerNeedsReconnect(t *testing.T) {
	const (
		serverName = "oauth"
		toolName   = "lookup"
		agentTool  = serverName + "__" + toolName
	)
	recorder := &mcpCallRecorder{}
	fake := newIntegrationOAuth(t, recorder)
	fake.mu.Lock()
	fake.expiresIn = 1
	fake.mu.Unlock()
	tr := startWith(t,
		"TRELIS_SECRET_KEY="+integrationSecretKey(),
		"TRELIS_SERVER_PUBLIC_URL=http://trelis.example.com")
	root := tr.operatorKey(t, "root")

	created := tr.post(t, "/mcp-servers", root, map[string]any{
		"name": serverName, "url": fake.mcpURL, "tools": []string{toolName},
		"auth": map[string]any{"kind": "oauth"},
	})
	if body := readBody(t, created); created.StatusCode != http.StatusCreated {
		t.Fatalf("POST /mcp-servers = %d %s, want 201", created.StatusCode, body)
	}
	completeOAuthConnect(t, tr, root, serverName, fake)

	// The one-second access token expires, and the next refresh is refused.
	time.Sleep(1500 * time.Millisecond)
	fake.mu.Lock()
	fake.refuseRefresh = true
	fake.mu.Unlock()

	alice := tr.principalKey(t, "alice")
	tr.provider.Script(modeltest.HasTool(agentTool),
		modeltest.Call(agentTool, `{}`),
		modeltest.Text("Máy chủ cần kết nối lại."))
	answerWithToolApproval(t, tr, alice, "Mã tra cứu là gì?")

	item := waitForMCPServer(t, tr, root, serverName, "needs_reconnect")
	if !item.Auth.OAuthConnected {
		t.Errorf("server = %+v, want the token row kept for a reconnect", item)
	}

	// The next answer must not offer the refused server's tool.
	before := len(tr.provider.Requests(modeltest.ChatCompletions))
	tr.provider.Script(modeltest.Any(), modeltest.Text("Máy chủ cần kết nối lại."))
	answerWithToolApproval(t, tr, alice, "Mã tra cứu là gì?")
	requests := tr.provider.Requests(modeltest.ChatCompletions)
	if len(requests) <= before {
		t.Fatalf("provider requests = %d, want the second answer to reach the model", len(requests))
	}
	if offered := chatTools(t, requests[before].Body); slices.Contains(offered, agentTool) {
		t.Errorf("offered tools = %v, want the needs_reconnect server's tool left out", offered)
	}
}

// TestAChangedURLDuringConnectRejectsTheOldCallback covers the race between a
// pending consent and an operator's edit: the row's auth generation moves, the
// old callback is refused and its authorization server's token is never stored
// against the new URL.
func TestAChangedURLDuringConnectRejectsTheOldCallback(t *testing.T) {
	oldRecorder := &mcpCallRecorder{}
	oldFake := newIntegrationOAuth(t, oldRecorder)
	nextRecorder := &mcpCallRecorder{}
	nextFake := newIntegrationOAuth(t, nextRecorder)
	tr := startWith(t,
		"TRELIS_SECRET_KEY="+integrationSecretKey(),
		"TRELIS_SERVER_PUBLIC_URL=http://trelis.example.com")
	root := tr.operatorKey(t, "root")

	created := tr.post(t, "/mcp-servers", root, map[string]any{
		"name": "oauth", "url": oldFake.mcpURL, "tools": []string{"lookup"},
		"auth": map[string]any{"kind": "oauth"},
	})
	if body := readBody(t, created); created.StatusCode != http.StatusCreated {
		t.Fatalf("POST /mcp-servers = %d %s, want 201", created.StatusCode, body)
	}
	connect := tr.post(t, "/mcp-servers/oauth/oauth/connect", root, nil)
	connectBody := readBody(t, connect)
	if connect.StatusCode != http.StatusOK {
		t.Fatalf("POST connect = %d %s, want 200", connect.StatusCode, connectBody)
	}
	var envelope struct {
		Data struct {
			AuthorizationURL string `json:"authorization_url"`
		} `json:"data"`
	}
	if err := json.Unmarshal(connectBody, &envelope); err != nil {
		t.Fatalf("decode the connect response: %v", err)
	}
	code, state := oldFake.issueCode(t, envelope.Data.AuthorizationURL)

	updated := tr.put(t, "/mcp-servers/oauth", root, map[string]any{
		"url": nextFake.mcpURL, "tools": []string{"lookup"},
	})
	if body := readBody(t, updated); updated.StatusCode != http.StatusOK {
		t.Fatalf("PUT /mcp-servers/oauth = %d %s, want 200", updated.StatusCode, body)
	}

	callback := tr.get(t, "/oauth/mcp/callback?code="+url.QueryEscape(code)+
		"&state="+url.QueryEscape(state), "")
	callbackBody := readBody(t, callback)
	if callback.StatusCode != http.StatusBadRequest ||
		!strings.Contains(string(callbackBody), "The connection could not be completed.") {
		t.Fatalf("GET the old callback = %d %s, want the generic failure page",
			callback.StatusCode, callbackBody)
	}

	list := tr.get(t, "/mcp-servers", root)
	var servers mcpServerListEnvelope
	if err := json.NewDecoder(list.Body).Decode(&servers); err != nil {
		t.Fatalf("decode the server list: %v", err)
	}
	for _, item := range servers.Data {
		if item.Name != "oauth" {
			continue
		}
		if item.URL != nextFake.mcpURL || item.Auth.OAuthConnected {
			t.Errorf("server = %+v, want the new URL with no token", item)
		}
	}
	if calls := nextRecorder.recorded(); len(calls) != 0 {
		t.Errorf("the new server was called = %+v, want no request with the old token", calls)
	}
}

// TestAFailedCodeExchangeAnswersTheFailurePage proves the callback page waits
// for the exchange: the fake token endpoint refuses the code, and the page
// reports failure instead of the success it would have shown on delivery.
func TestAFailedCodeExchangeAnswersTheFailurePage(t *testing.T) {
	recorder := &mcpCallRecorder{}
	fake := newIntegrationOAuth(t, recorder)
	tr := startWith(t,
		"TRELIS_SECRET_KEY="+integrationSecretKey(),
		"TRELIS_SERVER_PUBLIC_URL=http://trelis.example.com")
	root := tr.operatorKey(t, "root")

	created := tr.post(t, "/mcp-servers", root, map[string]any{
		"name": "oauth", "url": fake.mcpURL, "tools": []string{"lookup"},
		"auth": map[string]any{"kind": "oauth"},
	})
	if body := readBody(t, created); created.StatusCode != http.StatusCreated {
		t.Fatalf("POST /mcp-servers = %d %s, want 201", created.StatusCode, body)
	}
	connect := tr.post(t, "/mcp-servers/oauth/oauth/connect", root, nil)
	connectBody := readBody(t, connect)
	if connect.StatusCode != http.StatusOK {
		t.Fatalf("POST connect = %d %s, want 200", connect.StatusCode, connectBody)
	}
	var envelope struct {
		Data struct {
			AuthorizationURL string `json:"authorization_url"`
		} `json:"data"`
	}
	if err := json.Unmarshal(connectBody, &envelope); err != nil {
		t.Fatalf("decode the connect response: %v", err)
	}
	code, state := fake.issueCode(t, envelope.Data.AuthorizationURL)
	fake.mu.Lock()
	fake.refuseCode = true
	fake.mu.Unlock()

	callback := tr.get(t, "/oauth/mcp/callback?code="+url.QueryEscape(code)+
		"&state="+url.QueryEscape(state), "")
	callbackBody := readBody(t, callback)
	if callback.StatusCode != http.StatusBadRequest ||
		!strings.Contains(string(callbackBody), "The connection could not be completed.") {
		t.Fatalf("GET the callback = %d %s, want the generic failure page",
			callback.StatusCode, callbackBody)
	}
	if strings.Contains(string(callbackBody), tokenEndpointBodyMarker) || strings.Contains(string(callbackBody), state) {
		t.Errorf("callback page = %s, want neither the exchange body nor the state", callbackBody)
	}
	if strings.Contains(tr.logs.String(), tokenEndpointBodyMarker) {
		t.Error("Trelis logged the token endpoint's response body")
	}
	// The exchange failed after the consent was consumed, so only a new
	// Connect can recover; either failure state is acceptable, but the server
	// must not be connected.
	item := waitForMCPServer(t, tr, root, "oauth", "needs_reconnect")
	if item.Auth.OAuthConnected {
		t.Errorf("server = %+v, want no token after the failed exchange", item)
	}
}
