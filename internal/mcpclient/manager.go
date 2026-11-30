package mcpclient

import (
	"context"
	"slices"
	"sync"

	"github.com/modelcontextprotocol/go-sdk/auth"
	"go.uber.org/zap"

	"github.com/phongnd2802/trelis/internal/config"
	"github.com/phongnd2802/trelis/internal/logger"
	"github.com/phongnd2802/trelis/internal/types"
	"github.com/phongnd2802/trelis/internal/types/interfaces"
)

// Manager owns one live session per MCP server, the YAML ones and the stored
// ones, and hands each Agent Answer a snapshot of the External Tools connected
// when it begins. A saved or removed server applies at once; a session that a
// still-running answer holds is kept open until that answer releases its
// snapshot (ADR-0012).
type Manager struct {
	mu      sync.Mutex
	servers map[string]*managedServer
	// order is the apply order, so snapshots offer tools in a stable order:
	// YAML entries first at startup, then stored servers by name.
	order []string
	// dial is Dial in production. Tests replace it with an in-memory
	// transport so no subprocess or network is needed.
	dial func(context.Context, config.MCPServer) (*Session, error)
	// endSession ends one session and logs its classified close failure. Tests
	// replace it to count closes.
	endSession func(context.Context, *Session)
}

// managedServer is one server's current entry. A replaced or removed entry is
// retired: it is closed when no snapshot holds it.
type managedServer struct {
	status  types.MCPConnectionStatus
	session *Session
	// owner is the OAuth dial this entry's session belongs to, nil for a
	// server that is not OAuth. A token failure names its owner so a retired
	// session cannot fail the entry that replaced it.
	owner *types.MCPAuthOwner
	// refs counts the snapshots that include this entry's session.
	refs    int
	retired bool
	closed  bool
}

// NewManager returns an MCP server manager with no server applied yet.
func NewManager() *Manager {
	return newManager(Dial)
}

// newManager is NewManager with the dial function injected, for tests.
func newManager(dial func(context.Context, config.MCPServer) (*Session, error)) *Manager {
	m := &Manager{
		servers: make(map[string]*managedServer),
		dial:    dial,
	}
	m.endSession = m.closeSession
	return m
}

var (
	_ interfaces.ExternalToolSource = (*Manager)(nil)
	_ interfaces.MCPServerManager   = (*Manager)(nil)
)

// Apply dials server and swaps its entry, returning the outcome. The dial runs
// outside the lock, so a slow server does not hold up a snapshot. A failed
// dial still replaces the entry: the server offers no tool and its status
// carries the classified cause, because the operator's saved definition is the
// one that now applies.
func (m *Manager) Apply(ctx context.Context, server config.MCPServer) types.MCPConnectionStatus {
	session, err := m.dial(ctx, server)
	status := types.MCPConnectionStatus{MissingTools: []string{}}
	if err != nil {
		failure := Classify(err)
		status.Failure = &types.MCPFailure{Cause: failure.Cause, Code: failure.Code}
		logMCPFailure(ctx, "mcp: server skipped", server.Name, failure)
	} else {
		status.Connected = true
		status.MissingTools = session.MissingTools()
		status.OfferedTools = session.OfferedTools()
		for _, tool := range status.MissingTools {
			logger.Ctx(ctx).Warn("mcp: configured tool not offered",
				zap.String("server", server.Name), zap.String("tool", tool))
		}
		logger.Ctx(ctx).Info("mcp: server connected",
			zap.String("server", server.Name), zap.Int("tools", len(session.Tools())))
	}

	m.mu.Lock()
	old := m.servers[server.Name]
	entry := &managedServer{status: status, session: session, owner: oauthOwner(server.OAuth)}
	if old == nil {
		m.order = append(m.order, server.Name)
	}
	m.servers[server.Name] = entry
	m.mu.Unlock()

	if old != nil {
		m.retire(ctx, old)
	}
	return status
}

// Fail replaces the server's entry with a failed one carrying cause, without
// dialling. The old session is retired: a snapshot still holding it keeps it
// open until that answer releases, while the next snapshot offers no tool for
// the server. It is how a server whose secret cannot be read, or whose OAuth
// token was refused, leaves the tool set.
//
// owner names the OAuth dial that failed. When it is non-nil and the current
// entry belongs to another dial, the failure is from a session a later apply
// replaced and is ignored, so an old refresh cannot knock out a healthy one.
func (m *Manager) Fail(ctx context.Context, name, cause string, owner *types.MCPAuthOwner) {
	status := types.MCPConnectionStatus{
		MissingTools: []string{},
		Failure:      &types.MCPFailure{Cause: cause},
	}

	m.mu.Lock()
	old := m.servers[name]
	if owner != nil && (old == nil || old.owner != owner) {
		m.mu.Unlock()
		logger.Ctx(ctx).Warn("mcp: stale OAuth token failure ignored",
			zap.String("server", name), zap.String("cause", cause))
		return
	}
	if old == nil {
		m.order = append(m.order, name)
	}
	m.servers[name] = &managedServer{status: status}
	m.mu.Unlock()

	if old != nil {
		m.retire(ctx, old)
	}
	logMCPFailure(ctx, "mcp: server unavailable", name, Failure{Cause: cause})
}

// Remove drops the server. An answer already running keeps its snapshot until
// it releases it, then the session closes.
func (m *Manager) Remove(ctx context.Context, name string) {
	m.mu.Lock()
	entry, ok := m.servers[name]
	if ok {
		delete(m.servers, name)
		if i := slices.Index(m.order, name); i >= 0 {
			m.order = slices.Delete(m.order, i, i+1)
		}
	}
	m.mu.Unlock()

	if ok {
		m.retire(ctx, entry)
	}
}

// retire marks a replaced or removed entry and closes it when no snapshot
// holds it.
func (m *Manager) retire(ctx context.Context, entry *managedServer) {
	m.mu.Lock()
	entry.retired = true
	closeNow := entry.refs == 0 && !entry.closed
	if closeNow {
		entry.closed = true
	}
	m.mu.Unlock()

	if closeNow {
		m.endSession(ctx, entry.session)
	}
}

// Snapshot returns the External Tools of every connected server, in apply
// order, and a release function. The sessions stay open until every snapshot
// that includes them has released, whether the server was replaced or removed
// meanwhile.
func (m *Manager) Snapshot() ([]interfaces.AgentTool, func()) {
	m.mu.Lock()
	entries := make([]*managedServer, 0, len(m.order))
	var tools []interfaces.AgentTool
	for _, name := range m.order {
		entry := m.servers[name]
		if entry == nil || entry.session == nil {
			continue
		}
		entry.refs++
		entries = append(entries, entry)
		tools = append(tools, entry.session.Tools()...)
	}
	m.mu.Unlock()

	var once sync.Once
	return tools, func() {
		once.Do(func() { m.release(entries) })
	}
}

// release drops the references of one snapshot and closes every retired entry
// whose last reference it held.
func (m *Manager) release(entries []*managedServer) {
	toClose := make([]*managedServer, 0, len(entries))
	m.mu.Lock()
	for _, entry := range entries {
		entry.refs--
		if entry.refs == 0 && entry.retired && !entry.closed {
			entry.closed = true
			toClose = append(toClose, entry)
		}
	}
	m.mu.Unlock()

	for _, entry := range toClose {
		m.endSession(context.Background(), entry.session)
	}
}

// Statuses returns every server's last connection outcome by name.
func (m *Manager) Statuses() map[string]types.MCPConnectionStatus {
	m.mu.Lock()
	defer m.mu.Unlock()
	statuses := make(map[string]types.MCPConnectionStatus, len(m.servers))
	for name, entry := range m.servers {
		statuses[name] = cloneStatus(entry.status)
	}
	return statuses
}

// Test dials server, returns every tool it offers and closes the session,
// storing nothing. A failed dial comes back as its classified failure, never
// the server's text.
func (m *Manager) Test(ctx context.Context, server config.MCPServer) ([]types.MCPToolInfo, *types.MCPFailure) {
	session, err := m.dial(ctx, server)
	if err != nil {
		failure := Classify(err)
		return nil, &types.MCPFailure{Cause: failure.Cause, Code: failure.Code}
	}
	tools := session.OfferedTools()
	m.endSession(ctx, session)
	return tools, nil
}

// Close closes every session, whether a snapshot still holds it or not. It
// runs at shutdown, after in-flight answers have finished, so no request
// context is available.
func (m *Manager) Close() {
	m.mu.Lock()
	toClose := make([]*managedServer, 0, len(m.servers))
	for _, entry := range m.servers {
		entry.retired = true
		if entry.session != nil && !entry.closed {
			entry.closed = true
			toClose = append(toClose, entry)
		}
	}
	m.servers = make(map[string]*managedServer)
	m.order = nil
	m.mu.Unlock()

	for _, entry := range toClose {
		m.endSession(context.Background(), entry.session)
	}
}

// closeSession ends one session and logs a failure with its fixed cause only.
func (m *Manager) closeSession(ctx context.Context, session *Session) {
	if session == nil {
		return
	}
	if err := session.Close(); err != nil {
		logMCPFailure(ctx, "mcp: closing server session failed", session.Name(), Classify(err))
	}
}

// cloneStatus copies a status so a caller cannot change the manager's stored
// slices.
func cloneStatus(status types.MCPConnectionStatus) types.MCPConnectionStatus {
	status.MissingTools = slices.Clone(status.MissingTools)
	status.OfferedTools = slices.Clone(status.OfferedTools)
	return status
}

// oauthOwner extracts the dial identity from an OAuth handler, nil for none.
func oauthOwner(handler auth.OAuthHandler) *types.MCPAuthOwner {
	if handler == nil {
		return nil
	}
	if owned, ok := handler.(interface{ Owner() *types.MCPAuthOwner }); ok {
		return owned.Owner()
	}
	return nil
}

// logMCPFailure logs a fixed cause for an MCP failure. The server's error
// message can carry content, so it is never logged.
func logMCPFailure(ctx context.Context, message, server string, failure Failure) {
	fields := []zap.Field{
		zap.String("server", server),
		zap.String("cause", failure.Cause),
	}
	if failure.Cause == CauseServerError {
		fields = append(fields, zap.Int64("code", failure.Code))
	}
	logger.Ctx(ctx).Warn(message, fields...)
}
