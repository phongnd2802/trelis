package repository

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/phongnd2802/trelis/internal/db"
	"github.com/phongnd2802/trelis/internal/db/sqlc"
	"github.com/phongnd2802/trelis/internal/types"
	"github.com/phongnd2802/trelis/internal/types/interfaces"
)

// ErrMCPServerExists means a stored MCP server already has that name.
var ErrMCPServerExists = errors.New("MCP server already exists")

// ErrMCPServerNotFound means no stored MCP server has that name. A YAML server
// is not stored, so its name is not found here either.
var ErrMCPServerNotFound = errors.New("MCP server not found")

type mcpServerRepository struct {
	store db.Store
}

// NewMCPServerRepository returns an MCPServerRepository on store.
func NewMCPServerRepository(store db.Store) interfaces.MCPServerRepository {
	return &mcpServerRepository{store: store}
}

// CreateMCPServer stores one HTTP MCP server and returns it with the ID and
// timestamps Postgres assigned.
func (r *mcpServerRepository) CreateMCPServer(ctx context.Context,
	server *types.MCPServerRecord,
) (*types.MCPServerRecord, error) {
	row, err := r.store.Querier(ctx).CreateMCPServer(ctx, sqlc.CreateMCPServerParams{
		Name:      server.Name,
		Url:       server.URL,
		TimeoutMs: mcpTimeoutMs(server.Timeout),
		Tools:     server.Tools,
	})
	if db.IsUniqueViolation(err) {
		return nil, fmt.Errorf("%w: %s", ErrMCPServerExists, server.Name)
	}
	if err != nil {
		return nil, fmt.Errorf("create MCP server %q: %w", server.Name, err)
	}
	return fromMCPServerRow(row), nil
}

// ListMCPServers returns every stored server by name.
func (r *mcpServerRepository) ListMCPServers(ctx context.Context) ([]types.MCPServerRecord, error) {
	rows, err := r.store.Querier(ctx).ListMCPServers(ctx)
	if err != nil {
		return nil, fmt.Errorf("list MCP servers: %w", err)
	}
	servers := make([]types.MCPServerRecord, len(rows))
	for i, row := range rows {
		servers[i] = *fromMCPServerRow(row)
	}
	return servers, nil
}

// UpdateMCPServer replaces one stored server's endpoint, timeout and
// allow-list by name.
func (r *mcpServerRepository) UpdateMCPServer(ctx context.Context,
	server *types.MCPServerRecord,
) (*types.MCPServerRecord, error) {
	row, err := r.store.Querier(ctx).UpdateMCPServer(ctx, sqlc.UpdateMCPServerParams{
		Url:       server.URL,
		TimeoutMs: mcpTimeoutMs(server.Timeout),
		Tools:     server.Tools,
		Name:      server.Name,
	})
	if errors.Is(err, db.ErrNotFound) {
		return nil, fmt.Errorf("%w: %s", ErrMCPServerNotFound, server.Name)
	}
	if err != nil {
		return nil, fmt.Errorf("update MCP server %q: %w", server.Name, err)
	}
	return fromMCPServerRow(row), nil
}

// DeleteMCPServer removes one stored server by name.
func (r *mcpServerRepository) DeleteMCPServer(ctx context.Context, name string) error {
	_, err := r.store.Querier(ctx).DeleteMCPServer(ctx, name)
	if errors.Is(err, db.ErrNotFound) {
		return fmt.Errorf("%w: %s", ErrMCPServerNotFound, name)
	}
	if err != nil {
		return fmt.Errorf("delete MCP server %q: %w", name, err)
	}
	return nil
}

// mcpTimeoutMs renders a nullable timeout for the bigint column: nil stays
// NULL so the 30s default applies, a set value is whole milliseconds. A
// positive value below 1ms is kept as 1ms, so the column's CHECK stays true and
// the bound is not lost to truncation.
func mcpTimeoutMs(timeout *time.Duration) pgtype.Int8 {
	if timeout == nil {
		return pgtype.Int8{}
	}
	ms := timeout.Milliseconds()
	if ms < 1 {
		ms = 1
	}
	return pgtype.Int8{Int64: ms, Valid: true}
}

func fromMCPServerRow(row sqlc.McpServer) *types.MCPServerRecord {
	server := &types.MCPServerRecord{
		ID:        row.ID,
		Name:      row.Name,
		URL:       row.Url,
		Tools:     row.Tools,
		CreatedAt: row.CreatedAt,
		UpdatedAt: row.UpdatedAt,
	}
	if server.Tools == nil {
		server.Tools = []string{}
	}
	if row.TimeoutMs.Valid {
		timeout := time.Duration(row.TimeoutMs.Int64) * time.Millisecond
		server.Timeout = &timeout
	}
	return server
}
