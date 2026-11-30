package repository

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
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
// timestamps Postgres assigned. The caller generates the ID so a secret's AAD
// can name the row before it exists.
func (r *mcpServerRepository) CreateMCPServer(ctx context.Context,
	server *types.MCPServerRecord,
) (*types.MCPServerRecord, error) {
	row, err := r.store.Querier(ctx).CreateMCPServer(ctx, sqlc.CreateMCPServerParams{
		ID:                   server.ID,
		Name:                 server.Name,
		Url:                  server.URL,
		TimeoutMs:            mcpTimeoutMs(server.Timeout),
		Tools:                server.Tools,
		AuthKind:             server.AuthKind,
		HeaderName:           mcpText(server.HeaderName),
		HeaderValueEnc:       server.HeaderValueEnc,
		OauthClientID:        mcpText(server.OAuthClientID),
		OauthClientSecretEnc: server.OAuthClientSecretEnc,
	})
	if db.IsUniqueViolation(err) {
		return nil, fmt.Errorf("%w: %s", ErrMCPServerExists, server.Name)
	}
	if err != nil {
		return nil, fmt.Errorf("create MCP server %q: %w", server.Name, err)
	}
	return fromMCPServerRow(row), nil
}

// ListMCPServers returns every stored server by name, with the state of any
// OAuth token row.
func (r *mcpServerRepository) ListMCPServers(ctx context.Context) ([]types.MCPServerRecord, error) {
	rows, err := r.store.Querier(ctx).ListMCPServers(ctx)
	if err != nil {
		return nil, fmt.Errorf("list MCP servers: %w", err)
	}
	servers := make([]types.MCPServerRecord, len(rows))
	for i, row := range rows {
		servers[i] = *fromListMCPServersRow(row)
	}
	return servers, nil
}

// GetMCPServer returns one stored server by name, with the state of its OAuth
// token row.
func (r *mcpServerRepository) GetMCPServer(ctx context.Context,
	name string,
) (*types.MCPServerRecord, error) {
	row, err := r.store.Querier(ctx).GetMCPServer(ctx, name)
	if errors.Is(err, db.ErrNotFound) {
		return nil, fmt.Errorf("%w: %s", ErrMCPServerNotFound, name)
	}
	if err != nil {
		return nil, fmt.Errorf("get MCP server %q: %w", name, err)
	}
	return fromGetMCPServerRow(row), nil
}

// UpdateMCPServer replaces one stored server's endpoint, timeout, allow-list
// and authentication by name. bumpAuthGeneration advances its auth generation
// so a token exchange started before the change writes nothing.
func (r *mcpServerRepository) UpdateMCPServer(ctx context.Context,
	server *types.MCPServerRecord, bumpAuthGeneration bool,
) (*types.MCPServerRecord, error) {
	row, err := r.store.Querier(ctx).UpdateMCPServer(ctx, sqlc.UpdateMCPServerParams{
		Url:                  server.URL,
		TimeoutMs:            mcpTimeoutMs(server.Timeout),
		Tools:                server.Tools,
		AuthKind:             server.AuthKind,
		HeaderName:           mcpText(server.HeaderName),
		HeaderValueEnc:       server.HeaderValueEnc,
		OauthClientID:        mcpText(server.OAuthClientID),
		OauthClientSecretEnc: server.OAuthClientSecretEnc,
		BumpAuthGeneration:   bumpAuthGeneration,
		Name:                 server.Name,
	})
	if errors.Is(err, db.ErrNotFound) {
		return nil, fmt.Errorf("%w: %s", ErrMCPServerNotFound, server.Name)
	}
	if err != nil {
		return nil, fmt.Errorf("update MCP server %q: %w", server.Name, err)
	}
	return fromMCPServerRow(row), nil
}

// DeleteMCPServer removes one stored server by name. Its token row cascades.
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

// GetMCPServerOAuthToken returns one server's token row, or nil when it has
// never connected.
func (r *mcpServerRepository) GetMCPServerOAuthToken(ctx context.Context,
	serverID uuid.UUID,
) (*types.MCPServerOAuthTokenRecord, error) {
	row, err := r.store.Querier(ctx).GetMCPServerOAuthToken(ctx, serverID)
	if errors.Is(err, db.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("get the OAuth token of MCP server %s: %w", serverID, err)
	}
	return fromMCPOAuthTokenRow(row), nil
}

// SaveMCPServerOAuthToken stores or replaces one server's token row, unless the
// server's auth generation moved past the token's. It reports whether a row was
// written.
func (r *mcpServerRepository) SaveMCPServerOAuthToken(ctx context.Context,
	token *types.MCPServerOAuthTokenRecord,
) (bool, error) {
	written, err := r.store.Querier(ctx).UpsertMCPServerOAuthToken(ctx, sqlc.UpsertMCPServerOAuthTokenParams{
		ServerID:        token.ServerID,
		AccessTokenEnc:  token.AccessTokenEnc,
		RefreshTokenEnc: token.RefreshTokenEnc,
		TokenType:       token.TokenType,
		ExpiresAt:       token.ExpiresAt,
		TokenUrl:        token.TokenURL,
		AuthStyle:       int32(token.AuthStyle),
		ClientID:        token.ClientID,
		ClientSecretEnc: token.ClientSecretEnc,
		Scopes:          token.Scopes,
		NeedsReconnect:  token.NeedsReconnect,
		AuthGeneration:  token.AuthGeneration,
	})
	if err != nil {
		return false, fmt.Errorf("save the OAuth token of MCP server %s: %w", token.ServerID, err)
	}
	return written == 1, nil
}

// DeleteMCPServerOAuthToken drops one server's token row. A server that has
// none is not an error.
func (r *mcpServerRepository) DeleteMCPServerOAuthToken(ctx context.Context,
	serverID uuid.UUID,
) error {
	if err := r.store.Querier(ctx).DeleteMCPServerOAuthToken(ctx, serverID); err != nil {
		return fmt.Errorf("delete the OAuth token of MCP server %s: %w", serverID, err)
	}
	return nil
}

// MarkMCPServerOAuthTokenNeedsReconnect flags one server's token as unusable
// until an operator connects again.
func (r *mcpServerRepository) MarkMCPServerOAuthTokenNeedsReconnect(ctx context.Context,
	serverID uuid.UUID,
) error {
	if err := r.store.Querier(ctx).MarkMCPServerOAuthTokenNeedsReconnect(ctx, serverID); err != nil {
		return fmt.Errorf("mark the OAuth token of MCP server %s: %w", serverID, err)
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

// mcpText renders an optional text column: empty stays NULL.
func mcpText(value string) pgtype.Text {
	if value == "" {
		return pgtype.Text{}
	}
	return pgtype.Text{String: value, Valid: true}
}

func fromMCPServerRow(row sqlc.McpServer) *types.MCPServerRecord {
	server := &types.MCPServerRecord{
		ID:                   row.ID,
		Name:                 row.Name,
		URL:                  row.Url,
		Tools:                row.Tools,
		AuthKind:             row.AuthKind,
		HeaderName:           row.HeaderName.String,
		HeaderValueEnc:       row.HeaderValueEnc,
		OAuthClientID:        row.OauthClientID.String,
		OAuthClientSecretEnc: row.OauthClientSecretEnc,
		AuthGeneration:       row.AuthGeneration,
		CreatedAt:            row.CreatedAt,
		UpdatedAt:            row.UpdatedAt,
	}
	applyMCPServerOptional(server, row.TimeoutMs)
	return server
}

func fromGetMCPServerRow(row sqlc.GetMCPServerRow) *types.MCPServerRecord {
	server := fromMCPServerRow(sqlc.McpServer{
		ID:                   row.ID,
		Name:                 row.Name,
		Url:                  row.Url,
		TimeoutMs:            row.TimeoutMs,
		Tools:                row.Tools,
		CreatedAt:            row.CreatedAt,
		UpdatedAt:            row.UpdatedAt,
		AuthKind:             row.AuthKind,
		HeaderName:           row.HeaderName,
		HeaderValueEnc:       row.HeaderValueEnc,
		OauthClientID:        row.OauthClientID,
		OauthClientSecretEnc: row.OauthClientSecretEnc,
		AuthGeneration:       row.AuthGeneration,
	})
	server.OAuthConnected = row.OauthConnected
	server.NeedsReconnect = row.NeedsReconnect
	return server
}

func fromListMCPServersRow(row sqlc.ListMCPServersRow) *types.MCPServerRecord {
	server := fromMCPServerRow(sqlc.McpServer{
		ID:                   row.ID,
		Name:                 row.Name,
		Url:                  row.Url,
		TimeoutMs:            row.TimeoutMs,
		Tools:                row.Tools,
		CreatedAt:            row.CreatedAt,
		UpdatedAt:            row.UpdatedAt,
		AuthKind:             row.AuthKind,
		HeaderName:           row.HeaderName,
		HeaderValueEnc:       row.HeaderValueEnc,
		OauthClientID:        row.OauthClientID,
		OauthClientSecretEnc: row.OauthClientSecretEnc,
		AuthGeneration:       row.AuthGeneration,
	})
	server.OAuthConnected = row.OauthConnected
	server.NeedsReconnect = row.NeedsReconnect
	return server
}

// applyMCPServerOptional fills the fields a zero row leaves empty, so a list
// item always renders [] for tools and nil for the default timeout.
func applyMCPServerOptional(server *types.MCPServerRecord, timeoutMs pgtype.Int8) {
	if server.Tools == nil {
		server.Tools = []string{}
	}
	if timeoutMs.Valid {
		timeout := time.Duration(timeoutMs.Int64) * time.Millisecond
		server.Timeout = &timeout
	}
}

func fromMCPOAuthTokenRow(row sqlc.McpServerOauthToken) *types.MCPServerOAuthTokenRecord {
	token := &types.MCPServerOAuthTokenRecord{
		ServerID:        row.ServerID,
		AccessTokenEnc:  row.AccessTokenEnc,
		RefreshTokenEnc: row.RefreshTokenEnc,
		TokenType:       row.TokenType,
		ExpiresAt:       row.ExpiresAt,
		TokenURL:        row.TokenUrl,
		AuthStyle:       int(row.AuthStyle),
		ClientID:        row.ClientID,
		ClientSecretEnc: row.ClientSecretEnc,
		Scopes:          row.Scopes,
		NeedsReconnect:  row.NeedsReconnect,
		UpdatedAt:       row.UpdatedAt,
	}
	if token.Scopes == nil {
		token.Scopes = []string{}
	}
	return token
}
