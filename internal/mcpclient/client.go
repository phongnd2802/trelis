// Package mcpclient connects an Agent Answer to External Tools offered by
// MCP servers outside Trelis. Only the servers and tools named in config are
// reached, and every result is wrapped as untrusted before the model reads it.
package mcpclient

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os/exec"
	"slices"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/phongnd2802/trelis/internal/config"
	"github.com/phongnd2802/trelis/internal/types"
	"github.com/phongnd2802/trelis/internal/types/interfaces"
)

// Session is one connected MCP server: its client session and the External
// Tools the allow-list keeps from what the server offers.
type Session struct {
	name    string
	client  *mcp.ClientSession
	tools   []interfaces.AgentTool
	missing []string
	offered []types.MCPToolInfo
}

// Name is the server's configured name.
func (s *Session) Name() string { return s.name }

// Tools are the allow-listed External Tools the server offers, in config
// order.
func (s *Session) Tools() []interfaces.AgentTool { return slices.Clone(s.tools) }

// MissingTools are the configured tool names the server did not offer. They
// were skipped, not registered.
func (s *Session) MissingTools() []string { return slices.Clone(s.missing) }

// OfferedTools are every tool the server offers, by name, whatever the
// allow-list kept. A test connection reports them so an operator can pick the
// allow-list.
func (s *Session) OfferedTools() []types.MCPToolInfo { return slices.Clone(s.offered) }

// Close ends the session. For a stdio server this stops the subprocess.
func (s *Session) Close() error { return s.client.Close() }

// Dial connects to server over the transport its config names. ctx bounds the
// stdio subprocess's lifetime, so a command is stopped when the process's
// context ends. A failed connect closes the transport before Dial returns,
// which stops a stdio subprocess.
func Dial(ctx context.Context, server config.MCPServer) (*Session, error) {
	transport, err := transport(ctx, server)
	if err != nil {
		return nil, err
	}
	return connect(ctx, server, transport)
}

// transport builds the SDK transport for server. It is separate from connect
// so tests can pass an in-memory transport that never leaves the process.
func transport(ctx context.Context, server config.MCPServer) (mcp.Transport, error) {
	switch server.Transport {
	case config.MCPTransportStdio:
		return &mcp.CommandTransport{Command: exec.CommandContext(ctx, server.Command, server.Args...)}, nil
	case config.MCPTransportHTTP:
		return httpTransport(server)
	default:
		return nil, fmt.Errorf("mcp client: server %q: unsupported transport %q", server.Name, server.Transport)
	}
}

// httpTransport builds the streamable HTTP transport for server's auth kind.
// A header server sets its header on every request; an OAuth server hands the
// SDK the handler the service built, so the SDK can ask for consent and send
// the bearer token. Without OAuth, a 401 or 403 becomes ErrUnauthorized so a
// test connection or a save can report the classified cause.
//
// The transport opens no standalone SSE stream. The HTTP client's timeout
// would cut that long-lived GET every timeout, and after five reconnects the
// SDK closes the whole session, so an idle server's tools failed about a
// minute after connecting (#291). Trelis needs no server-initiated messages:
// it offers no sampling or elicitation, and each answer snapshots the tool
// set rather than following list changes.
func httpTransport(server config.MCPServer) (mcp.Transport, error) {
	client := &http.Client{Timeout: server.TimeoutOrDefault()}
	streamable := &mcp.StreamableClientTransport{
		Endpoint: server.URL, HTTPClient: client, DisableStandaloneSSE: true,
	}
	switch server.Auth {
	case "", types.MCPAuthNone:
		client.Transport = unauthorizedTransport{next: http.DefaultTransport}
	case types.MCPAuthHeader:
		client.Transport = unauthorizedTransport{next: headerTransport{
			name: server.HeaderName, value: server.HeaderValue, next: http.DefaultTransport,
		}}
	case types.MCPAuthOAuth:
		if server.OAuth == nil {
			return nil, fmt.Errorf("mcp client: server %q: oauth is selected but no handler is configured", server.Name)
		}
		streamable.OAuthHandler = server.OAuth
	default:
		return nil, fmt.Errorf("mcp client: server %q: unsupported auth kind %q", server.Name, server.Auth)
	}
	return streamable, nil
}

// headerTransport sets one static header on every request to an MCP server. It
// clones the request, so the caller's request is left as it was.
type headerTransport struct {
	name  string
	value string
	next  http.RoundTripper
}

// RoundTrip adds the header to a clone of req.
func (t headerTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	clone := req.Clone(req.Context())
	clone.Header.Set(t.name, t.value)
	return t.next.RoundTrip(clone)
}

// unauthorizedTransport turns a 401 or 403 response into ErrUnauthorized. The
// SDK would otherwise report only the status text, which Classify cannot tell
// from any other transport failure. It is not used for an OAuth server: there
// the SDK needs the response to start the authorization flow.
type unauthorizedTransport struct {
	next http.RoundTripper
}

// RoundTrip fails on a 401 or 403 and closes the response, so nothing reads a
// rejected body.
func (t unauthorizedTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := t.next.RoundTrip(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		_ = resp.Body.Close()
		return nil, fmt.Errorf("%w: HTTP %d", ErrUnauthorized, resp.StatusCode)
	}
	return resp, nil
}

// connect connects over transport, lists the server's tools, and keeps only
// the configured ones as External Tools. A configured tool the server does
// not offer is reported in MissingTools and skipped. Connecting and listing
// are bounded by the server's timeout.
func connect(ctx context.Context, server config.MCPServer, transport mcp.Transport) (*Session, error) {
	if transport == nil {
		return nil, errors.New("mcp client: no transport")
	}
	timeout := server.TimeoutOrDefault()
	connectCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	client := mcp.NewClient(&mcp.Implementation{Name: "trelis", Version: "1"}, nil)
	session, err := client.Connect(connectCtx, transport, nil)
	if err != nil {
		return nil, fmt.Errorf("mcp client: connect to server %q: %w", server.Name, err)
	}

	offered := make(map[string]*mcp.Tool)
	allOffered := make([]types.MCPToolInfo, 0)
	for tool, err := range session.Tools(connectCtx, nil) {
		if err != nil {
			_ = session.Close()
			return nil, fmt.Errorf("mcp client: list tools of server %q: %w", server.Name, err)
		}
		if tool != nil {
			offered[tool.Name] = tool
			allOffered = append(allOffered, types.MCPToolInfo{
				Name:        tool.Name,
				Description: tool.Description,
			})
		}
	}
	slices.SortFunc(allOffered, func(a, b types.MCPToolInfo) int {
		return strings.Compare(a.Name, b.Name)
	})

	tools := make([]interfaces.AgentTool, 0, len(server.Tools))
	missing := make([]string, 0)
	for _, name := range server.Tools {
		tool, ok := offered[name]
		if !ok {
			missing = append(missing, name)
			continue
		}
		tools = append(tools, &externalTool{
			client:  session,
			server:  server.Name,
			tool:    tool,
			timeout: timeout,
		})
	}
	return &Session{name: server.Name, client: session, tools: tools, missing: missing, offered: allOffered}, nil
}
