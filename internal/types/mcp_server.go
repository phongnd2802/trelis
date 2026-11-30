package types

import (
	"fmt"
	"time"

	"github.com/google/uuid"
)

// The sources an MCP server entry comes from, as GET /mcp-servers reports
// them: config is an entry from mcp.servers in the YAML file, api is one an
// operator stored through the API.
const (
	MCPServerSourceConfig = "config"
	MCPServerSourceAPI    = "api"
)

// The connection states GET /mcp-servers reports for one server.
const (
	// MCPStateConnected means the server was dialled and its allow-listed
	// tools are offered to the next Agent Answer.
	MCPStateConnected = "connected"
	// MCPStateFailed means the last dial failed; the status carries the
	// log-safe cause.
	MCPStateFailed = "failed"
	// MCPStateConflict means a stored server's name is now also used by a YAML
	// entry, so the stored row is skipped.
	MCPStateConflict = "conflict"
	// MCPStateNeedsReconnect means an OAuth server's token was refused or its
	// refresh failed, so its tools stay out until an operator connects it
	// again.
	MCPStateNeedsReconnect = "needs_reconnect"
	// MCPStateNotConnected means an OAuth server has never completed the
	// browser consent its tokens need.
	MCPStateNotConnected = "not_connected"
)

// The fixed causes an MCP failure is classified as. They are the only part of
// an MCP error a response or a log record may carry.
const (
	MCPFailureTimeout     = "timeout"
	MCPFailureCanceled    = "canceled"
	MCPFailureServerError = "server_error"
	MCPFailureTransport   = "transport"
	// MCPFailureUnauthorized means the server answered 401 or 403 to a static
	// header or to no authentication at all.
	MCPFailureUnauthorized = "unauthorized"
	// MCPFailureNotConnected means an OAuth server has no tokens yet, so a
	// request needs consent that only Connect can ask for.
	MCPFailureNotConnected = "not_connected"
	// MCPFailureNeedsReconnect means an OAuth token was refused or its refresh
	// failed.
	MCPFailureNeedsReconnect = "needs_reconnect"
	// MCPFailureSecretKeyMissing means the server needs a stored secret but
	// TRELIS_SECRET_KEY is not configured; it is not dialled.
	MCPFailureSecretKeyMissing = "secret_key_missing"
	// MCPFailureSecretUnreadable means a stored ciphertext cannot be opened
	// with the configured key; the server is not dialled.
	MCPFailureSecretUnreadable = "secret_unreadable"
	// MCPFailureStorage means a stored server's row could not be read or
	// written when its connection state had to be settled; it fails closed.
	MCPFailureStorage = "storage"
)

// The authentication kinds a stored MCP server may use. A YAML entry is
// always MCPAuthNone and cannot set the others.
const (
	// MCPAuthNone sends no authentication.
	MCPAuthNone = "none"
	// MCPAuthHeader sends one static header on every request.
	MCPAuthHeader = "header"
	// MCPAuthOAuth runs OAuth 2.1 Authorization Code through the MCP
	// Authorization flow.
	MCPAuthOAuth = "oauth"
)

// MCPFailure is the log-safe classification of an MCP connect, call or close
// error: a fixed cause, plus the server's numeric JSON-RPC code when the cause
// is server_error. It never carries the server's message.
type MCPFailure struct {
	Cause string `json:"cause"`
	Code  int64  `json:"code,omitempty"`
}

// MCPConnectionStatus is one MCP server's last connection outcome: whether it
// connected, the allow-listed tools it did not offer, every tool it offered,
// and the classified failure when it did not connect.
type MCPConnectionStatus struct {
	Connected    bool
	MissingTools []string
	// OfferedTools are every tool a connected server offers, sorted by name,
	// whatever the allow-list kept. It is empty when the server did not
	// connect.
	OfferedTools []MCPToolInfo
	Failure      *MCPFailure
}

// MCPServer is one MCP server as GET /mcp-servers lists it. A YAML entry is
// source config and read-only through the API; a stored one is source api.
// A stdio entry carries no URL, and neither source ever exposes a command or
// argument.
type MCPServer struct {
	Name      string `json:"name"`
	Source    string `json:"source"`
	Transport string `json:"transport"`
	URL       string `json:"url,omitempty"`
	// Timeout is the effective timeout as a Go duration string, e.g. "30s".
	Timeout string   `json:"timeout"`
	Tools   []string `json:"tools"`
	// OfferedTools are every tool the server offers, by name, when it is
	// connected; empty for any other status. A listed tool need not be on the
	// allow-list.
	OfferedTools []MCPToolInfo `json:"offered_tools"`
	// Status is connected, failed, conflict, needs_reconnect or not_connected.
	Status string `json:"status"`
	// MissingTools are the allow-listed tools the server did not offer.
	MissingTools []string `json:"missing_tools"`
	// LastError is the classified failure of the last dial, or nil when it
	// connected.
	LastError *MCPFailure `json:"last_error"`
	// Auth is how the server authenticates, with secret values never
	// returned, only whether each is set.
	Auth MCPServerAuth `json:"auth"`
}

// MCPServerAuth is the authentication part of one MCP server as the API
// renders it. A secret is write-only: the caller learns whether one is set,
// never its value, not even masked.
type MCPServerAuth struct {
	Kind string `json:"kind"`
	// HeaderName is the static header a header server sends.
	HeaderName string `json:"header_name,omitempty"`
	// HeaderValueSet reports whether a static header value is stored.
	HeaderValueSet bool `json:"header_value_set"`
	// ClientID is the pre-registered OAuth client id; empty means Dynamic
	// Client Registration.
	ClientID string `json:"client_id,omitempty"`
	// ClientSecretSet reports whether a pre-registered client secret is
	// stored.
	ClientSecretSet bool `json:"client_secret_set"`
	// OAuthConnected reports whether an OAuth token row is stored for the
	// server.
	OAuthConnected bool `json:"oauth_connected"`
}

// MCPServerAuthInput is the auth part of a create or update body. A nil
// HeaderValue or ClientSecret leaves the stored one in place on update; a set
// value replaces it. On create, a header value is required and a client
// secret needs a client id.
type MCPServerAuthInput struct {
	Kind         string  `json:"kind"`
	HeaderName   string  `json:"header_name,omitempty"`
	HeaderValue  *string `json:"header_value,omitempty"`
	ClientID     string  `json:"client_id,omitempty"`
	ClientSecret *string `json:"client_secret,omitempty"`
}

// MCPServerConnectResult is what POST /mcp-servers/{name}/oauth/connect
// answers: the authorization URL the browser must open, or connected when
// the stored token was accepted without asking.
type MCPServerConnectResult struct {
	AuthorizationURL string `json:"authorization_url,omitempty"`
	Status           string `json:"status,omitempty"`
}

// MCPOAuthCallback is one authorization server redirect to
// GET /oauth/mcp/callback. Error carries the redirect's error parameter, such
// as access_denied.
type MCPOAuthCallback struct {
	Code  string
	State string
	Iss   string
	Error string
}

// MCPServerCreate is the body of POST /mcp-servers. It has no transport,
// command or args field: every server created through the API is http.
type MCPServerCreate struct {
	Name string `json:"name"`
	URL  string `json:"url"`
	// Tools is the allow-list of server-side tool names.
	Tools []string `json:"tools"`
	// Timeout is a Go duration string such as "5s"; nil takes the 30s default.
	Timeout *string `json:"timeout"`
	// Auth is how the server authenticates; nil means none.
	Auth *MCPServerAuthInput `json:"auth"`
}

// MCPServerUpdate is the body of PUT /mcp-servers/{name}. The name comes from
// the path and cannot change, and there is no transport, command or args
// field. A nil Auth keeps the stored authentication, and a nil secret input
// keeps the stored secret.
type MCPServerUpdate struct {
	URL   string   `json:"url"`
	Tools []string `json:"tools"`
	// Timeout is a Go duration string such as "5s"; nil resets it to the 30s
	// default.
	Timeout *string `json:"timeout"`
	// Auth is how the server authenticates; nil keeps the stored kind and
	// values.
	Auth *MCPServerAuthInput `json:"auth"`
}

// MCPServerTestRequest is the body of POST /mcp-servers/test: one streamable
// HTTP endpoint to dial, storing nothing. Auth may select no authentication
// or a static header to try; OAuth is not offered here because only the
// Connect action completes it.
type MCPServerTestRequest struct {
	URL string `json:"url"`
	// Timeout is a Go duration string such as "5s"; nil takes the 30s default.
	Timeout *string `json:"timeout"`
	// Auth is the authentication to try; nil means none.
	Auth *MCPServerAuthInput `json:"auth"`
}

// MCPToolInfo is one tool an MCP server offers, as a test connection reports
// it.
type MCPToolInfo struct {
	Name        string `json:"name"`
	Description string `json:"description"`
}

// MCPServerTestResult is what POST /mcp-servers/test answers: every tool the
// dialled server offered, in name order.
type MCPServerTestResult struct {
	Tools []MCPToolInfo `json:"tools"`
}

// MCPServerRecord is one stored MCP server row, before it is rendered as the
// API's MCPServer. Timeout nil means the default. The secret fields hold
// ciphertext, never a plaintext value.
type MCPServerRecord struct {
	ID                   uuid.UUID
	Name                 string
	URL                  string
	Timeout              *time.Duration
	Tools                []string
	AuthKind             string
	HeaderName           string
	HeaderValueEnc       []byte
	OAuthClientID        string
	OAuthClientSecretEnc []byte
	// AuthGeneration advances whenever the url, auth kind, client id or a
	// secret changes. A token exchange carries the generation it started
	// under, so a stale one writes nothing.
	AuthGeneration int64
	// OAuthConnected reports whether an OAuth token row exists for this
	// server; NeedsReconnect is that row's flag. They are read only with the
	// row, by the list or a single save.
	OAuthConnected bool
	NeedsReconnect bool
	CreatedAt      time.Time
	UpdatedAt      time.Time
}

// MCPServerOAuthTokenRecord is one server's stored OAuth token row. The
// secret fields hold ciphertext, never a plaintext token.
type MCPServerOAuthTokenRecord struct {
	ServerID        uuid.UUID
	AccessTokenEnc  []byte
	RefreshTokenEnc []byte
	TokenType       string
	ExpiresAt       *time.Time
	TokenURL        string
	AuthStyle       int
	ClientID        string
	ClientSecretEnc []byte
	Scopes          []string
	NeedsReconnect  bool
	UpdatedAt       time.Time
	// AuthGeneration is the mcp_servers generation the token was issued
	// under. A save whose generation is stale writes nothing; it is not a
	// token column.
	AuthGeneration int64
}

// MCPAuthOwner identifies the dial one OAuth handler belongs to. A token
// source reports a refused token with its owner, so the manager ignores a
// failure from a session that a later apply has already replaced.
type MCPAuthOwner struct {
	// id makes each owner a distinct value: two empty structs can share one
	// address, which would make every dial compare equal.
	id uuid.UUID
}

// NewMCPAuthOwner returns an owner no other dial shares.
func NewMCPAuthOwner() *MCPAuthOwner { return &MCPAuthOwner{id: uuid.New()} }

// MCPOAuthToken is one OAuth token in plaintext, as the token source produces
// it. The service seals it before it reaches the repository, a log or a
// response.
type MCPOAuthToken struct {
	AccessToken  string
	RefreshToken string
	TokenType    string
	ExpiresAt    *time.Time
	TokenURL     string
	AuthStyle    int
	ClientID     string
	ClientSecret string
	Scopes       []string
}

// String renders the token's client and endpoint without either token or the
// client secret, so a stray %v or a structured log cannot print one.
func (t MCPOAuthToken) String() string {
	return fmt.Sprintf("MCPOAuthToken{ClientID: %q, TokenURL: %q, Scopes: %v}", t.ClientID, t.TokenURL, t.Scopes)
}
