package interfaces

import (
	"context"

	"github.com/google/uuid"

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
	// Fail replaces the server's entry with a failed one carrying cause,
	// without dialling. It is how a server whose secret cannot be read, or
	// whose OAuth token was refused, leaves the tool set. owner names the dial
	// a token source belongs to; with a non-nil owner the entry is replaced
	// only when it is still that dial's, so a retired session's failure cannot
	// knock out a newer apply.
	Fail(ctx context.Context, name, cause string, owner *types.MCPAuthOwner)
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

// MCPTransactionRunner runs one MCP server use case in a transaction, so a
// row change and the token row it invalidates commit together. The server's
// db.Store implements it; only the service calls it (CODING_STANDARDS Layers).
type MCPTransactionRunner interface {
	ExecTx(ctx context.Context, fn func(ctx context.Context) error) error
}

// MCPOAuthTokenStore persists what an OAuth MCP server's token source
// produces, so a restart can refresh without the browser. It is implemented by
// the MCP server service with the repository, which seals every secret before
// it reaches Postgres.
type MCPOAuthTokenStore interface {
	// SaveMCPOAuthToken stores the token one server last issued, replacing the
	// previous row. serverID names the row a secret's AAD is bound to.
	SaveMCPOAuthToken(ctx context.Context, name string, serverID uuid.UUID,
		authGeneration int64, token *types.MCPOAuthToken) error
	// MarkMCPOAuthNeedsReconnect records that a server's token was refused or
	// could not be refreshed, and drops its tools from the next snapshot.
	// owner identifies the dial whose token failed.
	MarkMCPOAuthNeedsReconnect(ctx context.Context, name string, serverID uuid.UUID,
		owner *types.MCPAuthOwner) error
}

// MCPServerService is the service behind the operator's MCP server routes:
// list, create, update, delete, test connection, the OAuth Connect action and
// its public callback, and the startup load. The HTTP use cases fail closed
// for a caller that is not an operator; LoadStoredMCPServers and
// CompleteMCPOAuth run with no operator Principal (the browser carries no API
// key; the callback's state is the capability).
type MCPServerService interface {
	// ListMCPServers returns every YAML server in config order, then every
	// stored one by name. A stored server whose name a YAML entry also uses is
	// listed as a conflict.
	ListMCPServers(ctx context.Context) ([]types.MCPServer, error)
	// CreateMCPServer validates and stores a new HTTP server, then applies it
	// to the running tool set. A name used by a YAML entry or another stored
	// server is a conflict.
	CreateMCPServer(ctx context.Context, req types.MCPServerCreate) (*types.MCPServer, error)
	// UpdateMCPServer replaces the endpoint, timeout, allow-list and
	// authentication of one stored server, then applies it. A YAML name is a
	// conflict and an unknown stored name is not-found.
	UpdateMCPServer(ctx context.Context, name string, req types.MCPServerUpdate) (*types.MCPServer, error)
	// DeleteMCPServer removes one stored server and drops its session. A stored
	// row a YAML entry shadows is still removable; a YAML name with no stored
	// row is a conflict and an unknown stored name is not-found.
	DeleteMCPServer(ctx context.Context, name string) error
	// TestMCPServer dials an endpoint and returns every tool it offers, storing
	// nothing. An unreachable endpoint is a bad gateway error carrying only the
	// classified cause.
	TestMCPServer(ctx context.Context, req types.MCPServerTestRequest) (*types.MCPServerTestResult, error)
	// ConnectMCPServer starts the OAuth flow of one stored server. It answers
	// the authorization URL the browser must open, or connected when the stored
	// token was accepted without asking.
	ConnectMCPServer(ctx context.Context, name string) (*types.MCPServerConnectResult, error)
	// CompleteMCPOAuth delivers one authorization callback to the flow waiting
	// for it. Every failure is the same error: the caller answers one generic
	// page and leaks no detail.
	CompleteMCPOAuth(ctx context.Context, callback types.MCPOAuthCallback) error
	// LoadStoredMCPServers applies every stored server after the YAML ones at
	// startup. A stored name the YAML block also uses is skipped with a warning
	// and listed as a conflict.
	LoadStoredMCPServers(ctx context.Context) error
}

// MCPServerRepository persists the MCP servers an operator manages through the
// API (ADR-0012), including the OAuth token row each one may hold. The YAML
// servers are read from config, never stored.
type MCPServerRepository interface {
	// CreateMCPServer stores server. A taken name is ErrMCPServerExists.
	CreateMCPServer(ctx context.Context, server *types.MCPServerRecord) (*types.MCPServerRecord, error)
	// ListMCPServers returns every stored server by name, with its OAuth token
	// row's state.
	ListMCPServers(ctx context.Context) ([]types.MCPServerRecord, error)
	// GetMCPServer returns one stored server by name, with its OAuth token
	// row's state. An unknown name is ErrMCPServerNotFound.
	GetMCPServer(ctx context.Context, name string) (*types.MCPServerRecord, error)
	// UpdateMCPServer replaces server's endpoint, timeout, allow-list and
	// authentication by name. bumpAuthGeneration advances the row's auth
	// generation, invalidating a token exchange that started before the change.
	// An unknown name is ErrMCPServerNotFound.
	UpdateMCPServer(ctx context.Context, server *types.MCPServerRecord,
		bumpAuthGeneration bool) (*types.MCPServerRecord, error)
	// DeleteMCPServer removes the named server. An unknown name is
	// ErrMCPServerNotFound.
	DeleteMCPServer(ctx context.Context, name string) error
	// GetMCPServerOAuthToken returns one server's token row, or nil when it has
	// never connected.
	GetMCPServerOAuthToken(ctx context.Context, serverID uuid.UUID) (*types.MCPServerOAuthTokenRecord, error)
	// SaveMCPServerOAuthToken stores or replaces one server's token row. It
	// reports false when the server row's auth generation moved past
	// token.AuthGeneration, so nothing was written.
	SaveMCPServerOAuthToken(ctx context.Context,
		token *types.MCPServerOAuthTokenRecord) (bool, error)
	// DeleteMCPServerOAuthToken drops one server's token row. A server that has
	// none is not an error.
	DeleteMCPServerOAuthToken(ctx context.Context, serverID uuid.UUID) error
	// MarkMCPServerOAuthTokenNeedsReconnect flags one server's token as
	// unusable until an operator connects again.
	MarkMCPServerOAuthTokenNeedsReconnect(ctx context.Context, serverID uuid.UUID) error
}
