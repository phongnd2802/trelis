// Package mcpclient connects an Agent Answer to External Tools offered by
// MCP servers outside Trelis. Only the servers and tools named in config are
// reached, and every result is wrapped as untrusted before the model reads it.
package mcpclient

import (
	"context"
	"errors"
	"fmt"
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
		return &mcp.StreamableClientTransport{Endpoint: server.URL}, nil
	default:
		return nil, fmt.Errorf("mcp client: server %q: unsupported transport %q", server.Name, server.Transport)
	}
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
