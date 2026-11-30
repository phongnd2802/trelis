package types

import (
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
)

// The fixed causes an MCP failure is classified as. They are the only part of
// an MCP error a response or a log record may carry.
const (
	MCPFailureTimeout     = "timeout"
	MCPFailureCanceled    = "canceled"
	MCPFailureServerError = "server_error"
	MCPFailureTransport   = "transport"
)

// MCPFailure is the log-safe classification of an MCP connect, call or close
// error: a fixed cause, plus the server's numeric JSON-RPC code when the cause
// is server_error. It never carries the server's message.
type MCPFailure struct {
	Cause string `json:"cause"`
	Code  int64  `json:"code,omitempty"`
}

// MCPConnectionStatus is one MCP server's last connection outcome: whether it
// connected, the allow-listed tools it did not offer, and the classified
// failure when it did not connect.
type MCPConnectionStatus struct {
	Connected    bool
	MissingTools []string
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
	// Status is connected, failed or conflict.
	Status string `json:"status"`
	// MissingTools are the allow-listed tools the server did not offer.
	MissingTools []string `json:"missing_tools"`
	// LastError is the classified failure of the last dial, or nil when it
	// connected.
	LastError *MCPFailure `json:"last_error"`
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
}

// MCPServerUpdate is the body of PUT /mcp-servers/{name}. The name comes from
// the path and cannot change, and there is no transport, command or args
// field.
type MCPServerUpdate struct {
	URL   string   `json:"url"`
	Tools []string `json:"tools"`
	// Timeout is a Go duration string such as "5s"; nil resets it to the 30s
	// default.
	Timeout *string `json:"timeout"`
}

// MCPServerTestRequest is the body of POST /mcp-servers/test: one streamable
// HTTP endpoint to dial, storing nothing.
type MCPServerTestRequest struct {
	URL string `json:"url"`
	// Timeout is a Go duration string such as "5s"; nil takes the 30s default.
	Timeout *string `json:"timeout"`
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
// API's MCPServer. Timeout nil means the default.
type MCPServerRecord struct {
	ID        uuid.UUID
	Name      string
	URL       string
	Timeout   *time.Duration
	Tools     []string
	CreatedAt time.Time
	UpdatedAt time.Time
}
