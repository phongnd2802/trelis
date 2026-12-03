package main

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"html/template"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"go.uber.org/zap"
)

// codeTTL is how long an authorization code stays redeemable.
const codeTTL = 5 * time.Minute

// scope is the one scope the mock grants.
const scope = "calendar"

// client is a client registered through Dynamic Client Registration, or the
// one pre-registered client.
type client struct {
	secret       string
	redirectURIs []string // nil accepts any absolute redirect URI (pre-registered client)
	name         string
}

// grant is what an authorization code or a refresh token stands for.
type grant struct {
	clientID    string
	redirectURI string // codes only
	challenge   string // codes only
	resource    string
	expires     time.Time // codes only
}

// authServer is the mock OAuth 2.1 authorization server and the guard in
// front of the MCP endpoint. Everything lives in memory.
type authServer struct {
	log      *zap.Logger
	issuer   string
	tokenTTL time.Duration
	now      func() time.Time

	mu       sync.Mutex
	clients  map[string]client
	codes    map[string]grant
	refresh  map[string]grant
	accesses map[string]time.Time // access token → expiry
}

func newAuthServer(log *zap.Logger, issuer string, tokenTTL time.Duration, now func() time.Time) *authServer {
	return &authServer{
		log:      log,
		issuer:   issuer,
		tokenTTL: tokenTTL,
		now:      now,
		clients:  map[string]client{},
		codes:    map[string]grant{},
		refresh:  map[string]grant{},
		accesses: map[string]time.Time{},
	}
}

// routes serves the OAuth endpoints and mcp, which answers 401 with a
// resource_metadata pointer until the request carries a live access token.
func (a *authServer) routes(mcp http.Handler) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /.well-known/oauth-protected-resource", a.protectedResource)
	mux.HandleFunc("GET /.well-known/oauth-protected-resource/mcp", a.protectedResource)
	mux.HandleFunc("GET /.well-known/oauth-authorization-server", a.metadata)
	mux.HandleFunc("POST /register", a.register)
	mux.HandleFunc("GET /authorize", a.consentPage)
	mux.HandleFunc("POST /authorize", a.decide)
	mux.HandleFunc("POST /token", a.token)
	mux.Handle("/mcp", a.requireToken(mcp))
	return mux
}

// resourceURL is the MCP endpoint as the caller addressed it, so the resource
// a client sends matches whichever host name it dialled.
func resourceURL(r *http.Request) string {
	return "http://" + r.Host + "/mcp"
}

func (a *authServer) protectedResource(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"resource":                 resourceURL(r),
		"authorization_servers":    []string{a.issuer},
		"scopes_supported":         []string{scope},
		"bearer_methods_supported": []string{"header"},
	})
}

func (a *authServer) metadata(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"issuer":                                a.issuer,
		"authorization_endpoint":                a.issuer + "/authorize",
		"token_endpoint":                        a.issuer + "/token",
		"registration_endpoint":                 a.issuer + "/register",
		"response_types_supported":              []string{"code"},
		"grant_types_supported":                 []string{"authorization_code", "refresh_token"},
		"token_endpoint_auth_methods_supported": []string{"client_secret_post", "client_secret_basic", "none"},
		"code_challenge_methods_supported":      []string{"S256"},
		"scopes_supported":                      []string{scope, "offline_access"},
	})
}

// register implements RFC 7591 Dynamic Client Registration.
func (a *authServer) register(w http.ResponseWriter, r *http.Request) {
	var req struct {
		RedirectURIs []string `json:"redirect_uris"`
		ClientName   string   `json:"client_name"`
		AuthMethod   string   `json:"token_endpoint_auth_method"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || len(req.RedirectURIs) == 0 {
		oauthError(w, http.StatusBadRequest, "invalid_client_metadata", "redirect_uris is required")
		return
	}
	for _, u := range req.RedirectURIs {
		if !absoluteURL(u) {
			oauthError(w, http.StatusBadRequest, "invalid_redirect_uri", "every redirect URI must be absolute")
			return
		}
	}
	// RFC 7591 §2: an omitted method means client_secret_basic.
	method := req.AuthMethod
	switch method {
	case "":
		method = "client_secret_basic"
	case "none", "client_secret_basic", "client_secret_post":
	default:
		oauthError(w, http.StatusBadRequest, "invalid_client_metadata", "unsupported token_endpoint_auth_method")
		return
	}
	id, secret := randomToken("client"), ""
	if method != "none" {
		secret = randomToken("secret")
	}
	a.mu.Lock()
	a.clients[id] = client{secret: secret, redirectURIs: req.RedirectURIs, name: req.ClientName}
	a.mu.Unlock()
	a.log.Info("registered a client", zap.String("client_id", id), zap.String("auth_method", method))

	resp := map[string]any{
		"client_id":                  id,
		"client_id_issued_at":        a.now().Unix(),
		"redirect_uris":              req.RedirectURIs,
		"token_endpoint_auth_method": method,
		"grant_types":                []string{"authorization_code", "refresh_token"},
		"response_types":             []string{"code"},
	}
	if secret != "" {
		resp["client_secret"] = secret
		resp["client_secret_expires_at"] = 0
	}
	writeJSON(w, http.StatusCreated, resp)
}

// authorizeRequest is the validated query of an authorization request.
type authorizeRequest struct {
	ClientID, ClientName, RedirectURI, State, Challenge, Resource, Scope string
}

// parseAuthorize checks an authorization request. An error before the
// redirect URI is known is shown to the browser instead of redirected, as
// OAuth requires.
func (a *authServer) parseAuthorize(form url.Values) (authorizeRequest, error) {
	req := authorizeRequest{
		ClientID:    form.Get("client_id"),
		RedirectURI: form.Get("redirect_uri"),
		State:       form.Get("state"),
		Challenge:   form.Get("code_challenge"),
		Resource:    form.Get("resource"),
		Scope:       form.Get("scope"),
	}
	a.mu.Lock()
	c, ok := a.clients[req.ClientID]
	a.mu.Unlock()
	switch {
	case !ok:
		return req, fmt.Errorf("unknown client_id; this mock forgets clients when it restarts, so reconnect from Trelis")
	case c.redirectURIs == nil && !absoluteURL(req.RedirectURI),
		c.redirectURIs != nil && !slices.Contains(c.redirectURIs, req.RedirectURI):
		return req, fmt.Errorf("redirect_uri is not one the client registered")
	case form.Get("response_type") != "code":
		return req, fmt.Errorf("response_type must be code")
	case req.Challenge == "" || form.Get("code_challenge_method") != "S256":
		return req, fmt.Errorf("PKCE with code_challenge_method=S256 is required")
	}
	req.ClientName = c.name
	return req, nil
}

var consentTemplate = template.Must(template.New("consent").Parse(`<!DOCTYPE html>
<html lang="en"><head><meta charset="utf-8"><title>Mock calendar: authorize</title>
<style>body{font-family:system-ui,sans-serif;max-width:32rem;margin:4rem auto;padding:0 1rem}
button{font-size:1rem;padding:.5rem 1.25rem;margin-right:.5rem}code{word-break:break-all}</style></head>
<body><h1>Mock calendar</h1>
<p><strong>{{if .ClientName}}{{.ClientName}}{{else}}A client{{end}}</strong> asks to read and create events
on this calendar{{if .Resource}} at <code>{{.Resource}}</code>{{end}}.</p>
<p>This is a mock authorization server for Trelis development; nothing real is shared.</p>
<form method="post" action="/authorize">
{{range $k, $v := .Fields}}<input type="hidden" name="{{$k}}" value="{{$v}}">{{end}}
<button name="decision" value="approve">Approve</button>
<button name="decision" value="deny">Deny</button>
</form></body></html>`))

func (a *authServer) consentPage(w http.ResponseWriter, r *http.Request) {
	req, err := a.parseAuthorize(r.URL.Query())
	if err != nil {
		http.Error(w, "authorization request refused: "+err.Error(), http.StatusBadRequest)
		return
	}
	fields := map[string]string{}
	for k := range r.URL.Query() {
		fields[k] = r.URL.Query().Get(k)
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_ = consentTemplate.Execute(w, map[string]any{
		"ClientName": req.ClientName,
		"Resource":   req.Resource,
		"Fields":     fields,
	})
}

// decide turns the consent form into a redirect back to the client.
func (a *authServer) decide(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	req, err := a.parseAuthorize(r.PostForm)
	if err != nil {
		http.Error(w, "authorization request refused: "+err.Error(), http.StatusBadRequest)
		return
	}
	back, _ := url.Parse(req.RedirectURI) // registered, so it parses
	q := back.Query()
	q.Set("state", req.State)
	if r.PostForm.Get("decision") != "approve" {
		q.Set("error", "access_denied")
		back.RawQuery = q.Encode()
		a.log.Info("consent denied", zap.String("client_id", req.ClientID))
		http.Redirect(w, r, back.String(), http.StatusFound)
		return
	}
	code := randomToken("code")
	a.mu.Lock()
	a.codes[code] = grant{
		clientID:    req.ClientID,
		redirectURI: req.RedirectURI,
		challenge:   req.Challenge,
		resource:    req.Resource,
		expires:     a.now().Add(codeTTL),
	}
	a.mu.Unlock()
	q.Set("code", code)
	back.RawQuery = q.Encode()
	a.log.Info("consent approved", zap.String("client_id", req.ClientID))
	http.Redirect(w, r, back.String(), http.StatusFound)
}

func (a *authServer) token(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		oauthError(w, http.StatusBadRequest, "invalid_request", "bad form")
		return
	}
	clientID, ok := a.authenticateClient(r)
	if !ok {
		oauthError(w, http.StatusUnauthorized, "invalid_client", "client authentication failed")
		return
	}
	switch r.PostForm.Get("grant_type") {
	case "authorization_code":
		a.exchangeCode(w, r, clientID)
	case "refresh_token":
		a.refreshToken(w, r, clientID)
	default:
		oauthError(w, http.StatusBadRequest, "unsupported_grant_type", "")
	}
}

// authenticateClient accepts client_secret_post, client_secret_basic, or a
// public client (no secret) for a client registered without one.
func (a *authServer) authenticateClient(r *http.Request) (string, bool) {
	id, secret, basic := r.BasicAuth()
	if !basic {
		id, secret = r.PostForm.Get("client_id"), r.PostForm.Get("client_secret")
	}
	a.mu.Lock()
	c, ok := a.clients[id]
	a.mu.Unlock()
	if !ok {
		return "", false
	}
	return id, subtle.ConstantTimeCompare([]byte(c.secret), []byte(secret)) == 1
}

func (a *authServer) exchangeCode(w http.ResponseWriter, r *http.Request, clientID string) {
	code := r.PostForm.Get("code")
	a.mu.Lock()
	g, ok := a.codes[code]
	delete(a.codes, code) // single use, even when the exchange below fails
	a.mu.Unlock()
	switch {
	case !ok || a.now().After(g.expires):
		oauthError(w, http.StatusBadRequest, "invalid_grant", "unknown or expired code")
	case g.clientID != clientID:
		oauthError(w, http.StatusBadRequest, "invalid_grant", "code was issued to another client")
	case g.redirectURI != r.PostForm.Get("redirect_uri"):
		oauthError(w, http.StatusBadRequest, "invalid_grant", "redirect_uri does not match")
	case !pkceMatches(r.PostForm.Get("code_verifier"), g.challenge):
		oauthError(w, http.StatusBadRequest, "invalid_grant", "code_verifier does not match")
	default:
		a.log.Info("issued tokens for a code", zap.String("client_id", clientID))
		a.issue(w, grant{clientID: clientID, resource: g.resource})
	}
}

// refreshToken rotates the refresh token: the old one stops working.
func (a *authServer) refreshToken(w http.ResponseWriter, r *http.Request, clientID string) {
	old := r.PostForm.Get("refresh_token")
	a.mu.Lock()
	g, ok := a.refresh[old]
	delete(a.refresh, old)
	a.mu.Unlock()
	if !ok || g.clientID != clientID {
		oauthError(w, http.StatusBadRequest, "invalid_grant", "unknown refresh token")
		return
	}
	a.log.Info("refreshed tokens", zap.String("client_id", clientID))
	a.issue(w, g)
}

func (a *authServer) issue(w http.ResponseWriter, g grant) {
	access, refresh := randomToken("access"), randomToken("refresh")
	a.mu.Lock()
	a.accesses[access] = a.now().Add(a.tokenTTL)
	a.refresh[refresh] = g
	a.mu.Unlock()
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]any{
		"access_token":  access,
		"refresh_token": refresh,
		"token_type":    "Bearer",
		"expires_in":    int(a.tokenTTL.Seconds()),
		"scope":         scope,
	})
}

// requireToken lets a request through only with a live access token, and
// otherwise points the client at the protected-resource metadata.
func (a *authServer) requireToken(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		token, found := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		a.mu.Lock()
		expires, ok := a.accesses[token]
		a.mu.Unlock()
		if !found || !ok || a.now().After(expires) {
			w.Header().Set("WWW-Authenticate", fmt.Sprintf(
				`Bearer resource_metadata="http://%s/.well-known/oauth-protected-resource", scope="%s"`, r.Host, scope))
			if found && ok {
				w.Header().Set("WWW-Authenticate", w.Header().Get("WWW-Authenticate")+`, error="invalid_token"`)
			}
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// preRegister adds a client that skips Dynamic Client Registration, for
// Trelis's client ID and secret fields. It accepts any redirect URI.
func (a *authServer) preRegister(id, secret string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.clients[id] = client{secret: secret, name: "pre-registered client"}
}

func absoluteURL(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && u.Scheme != "" && u.Host != ""
}

func pkceMatches(verifier, challenge string) bool {
	sum := sha256.Sum256([]byte(verifier))
	return verifier != "" && base64.RawURLEncoding.EncodeToString(sum[:]) == challenge
}

func randomToken(prefix string) string {
	return prefix + "_" + rand.Text()
}

func writeJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

func oauthError(w http.ResponseWriter, status int, code, description string) {
	body := map[string]string{"error": code}
	if description != "" {
		body["error_description"] = description
	}
	writeJSON(w, status, body)
}
