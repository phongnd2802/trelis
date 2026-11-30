package config

import (
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/auth"

	"github.com/phongnd2802/trelis/internal/types"
)

// DefaultMCPTimeout bounds connecting to an MCP server and each External Tool
// call when a server leaves timeout out.
const DefaultMCPTimeout = 30 * time.Second

// DefaultMCPApprovalTimeout is how long a Tool Approval waits for the asking
// Principal when mcp.approval_timeout is left out.
const DefaultMCPApprovalTimeout = 2 * time.Minute

// maxMCPApprovalTimeout is the answer generation bound a Tool Approval must
// not outlive.
const maxMCPApprovalTimeout = types.AnswerGenerationTimeout

// The transports an MCP server entry may name.
const (
	// MCPTransportStdio spawns command with args and speaks MCP over its
	// standard input and output.
	MCPTransportStdio = "stdio"
	// MCPTransportHTTP speaks streamable HTTP at url.
	MCPTransportHTTP = "http"
)

// maxMCPToolNameLength is the chat API's limit on a function name, which the
// agent-facing <server>__<tool> name must fit.
const maxMCPToolNameLength = 64

// mcpNamePattern is what a server and tool name may contain. The
// agent-facing name joins a server and a tool with two underscores, so a name
// containing "__" is rejected separately and the two can never collide.
var mcpNamePattern = regexp.MustCompile(`^[a-zA-Z0-9_-]+$`)

// MCP is the allow-list of MCP servers whose tools an Agent Answer may call,
// and how long a Tool Approval waits. A server that is not listed is never
// contacted, and only the tools named under a listed server are offered.
type MCP struct {
	Servers []MCPServer `mapstructure:"servers"`
	// ApprovalTimeout bounds how long one External Tool call waits for its
	// Tool Approval. It must be greater than 0 and less than
	// types.AnswerGenerationTimeout, which bounds the whole answer.
	ApprovalTimeout time.Duration `mapstructure:"approval_timeout"`
}

// MCPServer is one allow-listed MCP server and the tools its Agent Answer may
// call.
type MCPServer struct {
	// Name identifies the server in config and prefixes every External
	// Tool's agent-facing name: <name>__<tool>.
	Name string `mapstructure:"name"`
	// Transport is stdio or http.
	Transport string `mapstructure:"transport"`
	// Command and Args start the stdio server. They are not used by http.
	Command string   `mapstructure:"command"`
	Args    []string `mapstructure:"args"`
	// URL is the streamable HTTP endpoint of an http server.
	URL string `mapstructure:"url"`
	// Tools are the server-side tool names this config allows. A tool the
	// server offers but this list leaves out is never offered to the model.
	Tools []string `mapstructure:"tools"`
	// Timeout bounds connecting to the server and each External Tool call.
	// Nil means DefaultMCPTimeout; a set value must be greater than zero.
	Timeout *time.Duration `mapstructure:"timeout"`
	// Auth is how a stored server authenticates: types.MCPAuthNone,
	// types.MCPAuthHeader or types.MCPAuthOAuth. A YAML entry is always none;
	// none of the auth fields is decoded from the YAML file (ADR-0013).
	Auth string `mapstructure:"-"`
	// HeaderName and HeaderValue are the static header a header server sends
	// on every request. HeaderValue is plaintext only until it is sealed; it
	// never reaches a log or a response.
	HeaderName  string `mapstructure:"-"`
	HeaderValue string `mapstructure:"-"`
	// OAuth is the authorization handler an oauth server dials with, built by
	// the service from the stored client and token.
	OAuth auth.OAuthHandler `mapstructure:"-"`
}

// String renders the server without the header value or the OAuth handler, so
// a stray %v or a structured log cannot print a secret.
func (s MCPServer) String() string {
	return fmt.Sprintf("MCPServer{Name: %q, Transport: %q, URL: %q, Auth: %q, HeaderName: %q, OAuth: %t}",
		s.Name, s.Transport, s.URL, s.Auth, s.HeaderName, s.OAuth != nil)
}

// TimeoutOrDefault is how long connecting to the server and each External
// Tool call may take.
func (s MCPServer) TimeoutOrDefault() time.Duration {
	if s.Timeout == nil {
		return DefaultMCPTimeout
	}
	return *s.Timeout
}

func init() {
	defaults["mcp.servers"] = []any{}
	defaults["mcp.approval_timeout"] = DefaultMCPApprovalTimeout
}

// validate reports why the MCP allow-list cannot run as written. Every error
// names the server's position and the offending key, since a list has no
// stable key of its own.
func (m MCP) validate() []error {
	var errs []error
	if m.ApprovalTimeout <= 0 || m.ApprovalTimeout >= maxMCPApprovalTimeout {
		errs = append(errs, fmt.Errorf("mcp.approval_timeout must be greater than 0 and less than %v, got %v",
			maxMCPApprovalTimeout, m.ApprovalTimeout))
	}
	firstIndex := make(map[string]int, len(m.Servers))
	for i, server := range m.Servers {
		key := fmt.Sprintf("mcp.servers[%d]", i)
		errs = append(errs, server.validate(key)...)
		if server.Name == "" {
			continue
		}
		if first, duplicate := firstIndex[server.Name]; duplicate {
			errs = append(errs, fmt.Errorf("%s.name %q is already used by mcp.servers[%d]", key, server.Name, first))
			continue
		}
		firstIndex[server.Name] = i
	}
	return errs
}

func (s MCPServer) validate(key string) []error {
	var errs []error
	switch {
	case strings.TrimSpace(s.Name) == "":
		errs = append(errs, fmt.Errorf("%s.name is required", key))
	case !mcpNamePattern.MatchString(s.Name):
		errs = append(errs, fmt.Errorf("%s.name %q must match %s", key, s.Name, mcpNamePattern))
	case strings.Contains(s.Name, "__"):
		errs = append(errs, fmt.Errorf("%s.name %q must not contain \"__\"", key, s.Name))
	}

	switch s.Transport {
	case MCPTransportStdio:
		if strings.TrimSpace(s.Command) == "" {
			errs = append(errs, fmt.Errorf("%s.command is required for a stdio server", key))
		}
		if s.URL != "" {
			errs = append(errs, fmt.Errorf("%s.url must not be set for a stdio server", key))
		}
	case MCPTransportHTTP:
		errs = append(errs, validateMCPURL(key+".url", s.URL)...)
		if s.Command != "" {
			errs = append(errs, fmt.Errorf("%s.command must not be set for an http server", key))
		}
		if len(s.Args) > 0 {
			errs = append(errs, fmt.Errorf("%s.args must not be set for an http server", key))
		}
	default:
		errs = append(errs, fmt.Errorf("%s.transport must be %q or %q, got %q",
			key, MCPTransportStdio, MCPTransportHTTP, s.Transport))
	}

	if len(s.Tools) == 0 {
		errs = append(errs, fmt.Errorf("%s.tools must list at least one tool", key))
	}
	seen := make(map[string]struct{}, len(s.Tools))
	for i, tool := range s.Tools {
		toolKey := fmt.Sprintf("%s.tools[%d]", key, i)
		if !mcpNamePattern.MatchString(tool) {
			errs = append(errs, fmt.Errorf("%s %q must match %s", toolKey, tool, mcpNamePattern))
		}
		if strings.Contains(tool, "__") {
			errs = append(errs, fmt.Errorf("%s %q must not contain \"__\"", toolKey, tool))
		}
		if _, duplicate := seen[tool]; duplicate {
			errs = append(errs, fmt.Errorf("%s %q is listed twice", toolKey, tool))
			continue
		}
		seen[tool] = struct{}{}
		if len(s.Name)+len("__")+len(tool) > maxMCPToolNameLength {
			errs = append(errs, fmt.Errorf("%s %q makes the External Tool name %q longer than %d characters",
				toolKey, tool, s.Name+"__"+tool, maxMCPToolNameLength))
		}
	}

	errs = append(errs, validateMCPTimeout(key+".timeout", s.Timeout)...)
	return errs
}

// ValidateMCPServer reports why one server entry cannot run, naming key in
// every message. The API reuses it for a created or updated server, so one set
// of rules decides both the YAML block and the stored servers.
func ValidateMCPServer(server MCPServer, key string) []error {
	return server.validate(key)
}

// ValidateMCPHTTPConnect reports why a test-connection request cannot dial:
// endpoint must be an absolute http(s) URL and timeout, when set, greater than
// zero. It checks only what a test connection sends, because that request
// carries no server name or allow-list.
func ValidateMCPHTTPConnect(endpoint string, timeout *time.Duration) []error {
	errs := validateMCPURL("url", endpoint)
	return append(errs, validateMCPTimeout("timeout", timeout)...)
}

// validateMCPURL reports why rawURL cannot be an MCP endpoint. key names the
// field in the message.
func validateMCPURL(key, rawURL string) []error {
	if strings.TrimSpace(rawURL) == "" {
		return []error{fmt.Errorf("%s is required", key)}
	}
	u, err := url.Parse(rawURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return []error{fmt.Errorf("%s %q must be an absolute http(s) URL", key, rawURL)}
	}
	return nil
}

// validateMCPTimeout reports a set timeout that is not greater than zero.
func validateMCPTimeout(key string, timeout *time.Duration) []error {
	if timeout != nil && *timeout <= 0 {
		return []error{fmt.Errorf("%s must be greater than 0, got %v", key, *timeout)}
	}
	return nil
}
