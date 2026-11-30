package interfaces

import (
	"context"

	"github.com/phongnd2802/trelis/internal/config"
	"github.com/phongnd2802/trelis/internal/types"
)

// ExternalToolSource supplies the External Tools of the MCP servers connected
// when an Agent Answer begins. The tools a snapshot returns stay usable until
// its release runs: a server replaced or removed in the meantime is kept open
// while any snapshot still holds it.
type ExternalToolSource interface {
	// Snapshot returns the External Tools to offer this answer, in server
	// order, and a release function the turn must call once when it is done
	// with them. Release is idempotent and never nil.
	Snapshot() (tools []AgentTool, release func())
}

// MCPServerManager owns one live session per MCP server, the YAML ones and the
// stored ones, and applies a saved or removed server at once (ADR-0012).
type MCPServerManager interface {
	// Apply dials server and swaps its entry, returning the outcome. A failed
	// dial replaces the entry with a failed status and offers no tool from it;
	// the caller stores the row anyway.
	Apply(ctx context.Context, server config.MCPServer) types.MCPConnectionStatus
	// Remove drops the server. A session a snapshot still holds is closed when
	// the last snapshot releases it.
	Remove(ctx context.Context, name string)
	// Statuses returns every server's last connection outcome by name.
	Statuses() map[string]types.MCPConnectionStatus
	// Test dials server, lists every tool it offers and closes the session,
	// storing nothing. A failed dial is returned as its classified failure.
	Test(ctx context.Context, server config.MCPServer) ([]types.MCPToolInfo, *types.MCPFailure)
	// Close closes every session, held by a snapshot or not.
	Close()
}

// MCPServerService is the service behind the operator's MCP server routes:
// list, create, update, delete, test connection and the startup load. The HTTP
// use cases fail closed for a caller that is not an operator;
// LoadStoredMCPServers runs at startup with no caller Principal.
type MCPServerService interface {
	// ListMCPServers returns every YAML server in config order, then every
	// stored one by name. A stored server whose name a YAML entry also uses is
	// listed as a conflict.
	ListMCPServers(ctx context.Context) ([]types.MCPServer, error)
	// CreateMCPServer validates and stores a new HTTP server, then applies it
	// to the running tool set. A name used by a YAML entry or another stored
	// server is a conflict.
	CreateMCPServer(ctx context.Context, req types.MCPServerCreate) (*types.MCPServer, error)
	// UpdateMCPServer replaces the endpoint, timeout and allow-list of one
	// stored server, then applies it. A YAML name is a conflict and an unknown
	// stored name is not-found.
	UpdateMCPServer(ctx context.Context, name string, req types.MCPServerUpdate) (*types.MCPServer, error)
	// DeleteMCPServer removes one stored server and drops its session. A stored
	// row a YAML entry shadows is still removable; a YAML name with no stored
	// row is a conflict and an unknown stored name is not-found.
	DeleteMCPServer(ctx context.Context, name string) error
	// TestMCPServer dials an endpoint and returns every tool it offers, storing
	// nothing. An unreachable endpoint is a bad gateway error carrying only the
	// classified cause.
	TestMCPServer(ctx context.Context, req types.MCPServerTestRequest) (*types.MCPServerTestResult, error)
	// LoadStoredMCPServers applies every stored server after the YAML ones at
	// startup. A stored name the YAML block also uses is skipped with a warning
	// and listed as a conflict.
	LoadStoredMCPServers(ctx context.Context) error
}

// MCPServerRepository persists the MCP servers an operator manages through the
// API (ADR-0012). The YAML servers are read from config, never stored.
type MCPServerRepository interface {
	// CreateMCPServer stores server. A taken name is ErrMCPServerExists.
	CreateMCPServer(ctx context.Context, server *types.MCPServerRecord) (*types.MCPServerRecord, error)
	// ListMCPServers returns every stored server by name.
	ListMCPServers(ctx context.Context) ([]types.MCPServerRecord, error)
	// UpdateMCPServer replaces server's endpoint, timeout and tools by name. An
	// unknown name is ErrMCPServerNotFound.
	UpdateMCPServer(ctx context.Context, server *types.MCPServerRecord) (*types.MCPServerRecord, error)
	// DeleteMCPServer removes the named server. An unknown name is
	// ErrMCPServerNotFound.
	DeleteMCPServer(ctx context.Context, name string) error
}
