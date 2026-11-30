package repository

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/phongnd2802/trelis/internal/types"
)

// storedMCPServer is one record for the repository tests; timeout nil means
// the default.
func storedMCPServer(name, url string, timeout *time.Duration, tools ...string) *types.MCPServerRecord {
	return &types.MCPServerRecord{
		ID: uuid.New(), Name: name, URL: url, Timeout: timeout, Tools: tools,
		AuthKind: types.MCPAuthNone,
	}
}

func TestMCPServerRepositoryStoresListsUpdatesAndDeletes(t *testing.T) {
	s, _ := seeded(t)
	repo := NewMCPServerRepository(s)
	ctx := context.Background()
	timeout := 5 * time.Second

	created, err := repo.CreateMCPServer(ctx,
		storedMCPServer("docs", "http://docs-mcp:8000/mcp", &timeout, "search", "fetch"))
	if err != nil {
		t.Fatalf("CreateMCPServer: %v", err)
	}
	if created.ID == uuid.Nil || created.CreatedAt.IsZero() || created.UpdatedAt.IsZero() {
		t.Errorf("created = %+v, want an id and timestamps", created)
	}
	if created.Name != "docs" || created.URL != "http://docs-mcp:8000/mcp" ||
		created.Timeout == nil || *created.Timeout != timeout ||
		!slices.Equal(created.Tools, []string{"search", "fetch"}) {
		t.Errorf("created = %+v, want the stored server", created)
	}

	if _, err := repo.CreateMCPServer(ctx,
		storedMCPServer("docs", "http://other/mcp", nil, "lookup")); !errors.Is(err, ErrMCPServerExists) {
		t.Errorf("duplicate CreateMCPServer = %v, want ErrMCPServerExists", err)
	}

	// A server that leaves timeout out keeps it nil, so the default applies
	// at use rather than being frozen into the row.
	if _, err := repo.CreateMCPServer(ctx,
		storedMCPServer("zeta", "http://zeta/mcp", nil, "lookup")); err != nil {
		t.Fatalf("CreateMCPServer(zeta): %v", err)
	}

	listed, err := repo.ListMCPServers(ctx)
	if err != nil {
		t.Fatalf("ListMCPServers: %v", err)
	}
	if len(listed) != 2 || listed[0].Name != "docs" || listed[1].Name != "zeta" {
		t.Fatalf("ListMCPServers = %+v, want docs then zeta by name", listed)
	}
	if listed[1].Timeout != nil {
		t.Errorf("zeta timeout = %v, want nil for the default", listed[1].Timeout)
	}
	if !slices.Equal(listed[0].Tools, []string{"search", "fetch"}) {
		t.Errorf("docs tools = %v, want the allow-list in order", listed[0].Tools)
	}

	newTimeout := 15 * time.Second
	updated, err := repo.UpdateMCPServer(ctx, &types.MCPServerRecord{
		Name: "docs", URL: "http://docs-mcp:9000/mcp", Timeout: &newTimeout,
		Tools: []string{"search"}, AuthKind: types.MCPAuthNone,
	}, false)
	if err != nil {
		t.Fatalf("UpdateMCPServer: %v", err)
	}
	if updated.ID != created.ID || updated.Name != "docs" || updated.URL != "http://docs-mcp:9000/mcp" ||
		updated.Timeout == nil || *updated.Timeout != newTimeout ||
		!slices.Equal(updated.Tools, []string{"search"}) {
		t.Errorf("updated = %+v, want the new endpoint, timeout and tools", updated)
	}
	if !updated.CreatedAt.Equal(created.CreatedAt) {
		t.Errorf("created_at = %v, want the original %v", updated.CreatedAt, created.CreatedAt)
	}

	if _, err := repo.UpdateMCPServer(ctx, storedMCPServer("missing", "http://missing/mcp", nil, "lookup"), false); !errors.Is(err, ErrMCPServerNotFound) {
		t.Errorf("UpdateMCPServer(unknown) = %v, want ErrMCPServerNotFound", err)
	}

	if err := repo.DeleteMCPServer(ctx, "docs"); err != nil {
		t.Fatalf("DeleteMCPServer: %v", err)
	}
	if err := repo.DeleteMCPServer(ctx, "docs"); !errors.Is(err, ErrMCPServerNotFound) {
		t.Errorf("DeleteMCPServer twice = %v, want ErrMCPServerNotFound", err)
	}
	listed, err = repo.ListMCPServers(ctx)
	if err != nil {
		t.Fatalf("ListMCPServers after delete: %v", err)
	}
	if len(listed) != 1 || listed[0].Name != "zeta" {
		t.Errorf("ListMCPServers after delete = %+v, want only zeta", listed)
	}
}

func TestMCPServerRepositoryKeepsAPositiveSubMillisecondTimeout(t *testing.T) {
	s, _ := seeded(t)
	repo := NewMCPServerRepository(s)
	timeout := 500 * time.Microsecond

	created, err := repo.CreateMCPServer(context.Background(),
		storedMCPServer("tiny", "http://tiny/mcp", &timeout, "lookup"))
	if err != nil {
		t.Fatalf("CreateMCPServer: %v", err)
	}
	if created.Timeout == nil || *created.Timeout != time.Millisecond {
		t.Errorf("timeout = %v, want the 1ms floor so the column's CHECK holds", created.Timeout)
	}
}

func TestMCPServerRepositoryRoundTripsAuthentication(t *testing.T) {
	s, _ := seeded(t)
	repo := NewMCPServerRepository(s)
	ctx := context.Background()

	server := storedMCPServer("docs", "http://docs/mcp", nil, "search")
	server.AuthKind = types.MCPAuthHeader
	server.HeaderName = "Authorization"
	server.HeaderValueEnc = []byte{1, 2, 3}
	server.OAuthClientID = "client-123"
	server.OAuthClientSecretEnc = []byte{4, 5}
	created, err := repo.CreateMCPServer(ctx, server)
	if err != nil {
		t.Fatalf("CreateMCPServer: %v", err)
	}
	if created.AuthKind != types.MCPAuthHeader || created.HeaderName != "Authorization" ||
		!slices.Equal(created.HeaderValueEnc, []byte{1, 2, 3}) ||
		created.OAuthClientID != "client-123" ||
		!slices.Equal(created.OAuthClientSecretEnc, []byte{4, 5}) {
		t.Errorf("created = %+v, want the auth fields back", created)
	}

	got, err := repo.GetMCPServer(ctx, "docs")
	if err != nil {
		t.Fatalf("GetMCPServer: %v", err)
	}
	if got.ID != created.ID || got.AuthKind != types.MCPAuthHeader ||
		got.HeaderName != "Authorization" || got.OAuthClientID != "client-123" ||
		got.OAuthConnected || got.NeedsReconnect {
		t.Errorf("GetMCPServer = %+v, want the row without a token", got)
	}

	// An absent optional column reads back empty, not as a stored value.
	plain := storedMCPServer("plain", "http://plain/mcp", nil, "lookup")
	if _, err := repo.CreateMCPServer(ctx, plain); err != nil {
		t.Fatalf("CreateMCPServer(plain): %v", err)
	}
	got, err = repo.GetMCPServer(ctx, "plain")
	if err != nil {
		t.Fatalf("GetMCPServer(plain): %v", err)
	}
	if got.HeaderName != "" || got.OAuthClientID != "" || got.OAuthClientSecretEnc != nil {
		t.Errorf("plain = %+v, want no auth values", got)
	}
	if _, err := repo.GetMCPServer(ctx, "missing"); !errors.Is(err, ErrMCPServerNotFound) {
		t.Errorf("GetMCPServer(missing) = %v, want ErrMCPServerNotFound", err)
	}
}

func TestMCPServerRepositoryStoresReadsFlagsAndCascadesAnOAuthToken(t *testing.T) {
	s, _ := seeded(t)
	repo := NewMCPServerRepository(s)
	ctx := context.Background()

	server := storedMCPServer("docs", "http://docs/mcp", nil, "search")
	server.AuthKind = types.MCPAuthOAuth
	created, err := repo.CreateMCPServer(ctx, server)
	if err != nil {
		t.Fatalf("CreateMCPServer: %v", err)
	}
	expires := time.Now().Add(time.Hour).UTC().Truncate(time.Second)
	token := &types.MCPServerOAuthTokenRecord{
		ServerID:        created.ID,
		AccessTokenEnc:  []byte{9, 8, 7},
		RefreshTokenEnc: []byte{6},
		TokenType:       "Bearer",
		ExpiresAt:       &expires,
		TokenURL:        "https://auth.example.com/token",
		AuthStyle:       2,
		ClientID:        "client-abc",
		ClientSecretEnc: []byte{5, 4},
		Scopes:          []string{"tools.read", "offline_access"},
	}
	if _, err := repo.SaveMCPServerOAuthToken(ctx, token); err != nil {
		t.Fatalf("SaveMCPServerOAuthToken: %v", err)
	}
	stored, err := repo.GetMCPServerOAuthToken(ctx, created.ID)
	if err != nil {
		t.Fatalf("GetMCPServerOAuthToken: %v", err)
	}
	if stored == nil || !slices.Equal(stored.AccessTokenEnc, token.AccessTokenEnc) ||
		!slices.Equal(stored.RefreshTokenEnc, token.RefreshTokenEnc) ||
		stored.TokenType != "Bearer" || stored.ExpiresAt == nil || !stored.ExpiresAt.Equal(expires) ||
		stored.TokenURL != token.TokenURL || stored.AuthStyle != 2 ||
		stored.ClientID != "client-abc" || !slices.Equal(stored.ClientSecretEnc, []byte{5, 4}) ||
		!slices.Equal(stored.Scopes, token.Scopes) || stored.NeedsReconnect {
		t.Errorf("stored token = %+v, want the token row back", stored)
	}

	listed, err := repo.ListMCPServers(ctx)
	if err != nil {
		t.Fatalf("ListMCPServers: %v", err)
	}
	if len(listed) != 1 || !listed[0].OAuthConnected || listed[0].NeedsReconnect {
		t.Errorf("listed = %+v, want one connected token row", listed)
	}

	if err := repo.MarkMCPServerOAuthTokenNeedsReconnect(ctx, created.ID); err != nil {
		t.Fatalf("MarkMCPServerOAuthTokenNeedsReconnect: %v", err)
	}
	listed, err = repo.ListMCPServers(ctx)
	if err != nil {
		t.Fatalf("ListMCPServers after flag: %v", err)
	}
	if !listed[0].NeedsReconnect {
		t.Error("listed needs_reconnect = false, want the flag set")
	}

	// A fresh token row replaces the old one and clears the flag.
	token.AccessTokenEnc = []byte{1, 1, 1}
	if _, err := repo.SaveMCPServerOAuthToken(ctx, token); err != nil {
		t.Fatalf("SaveMCPServerOAuthToken(fresh): %v", err)
	}
	stored, err = repo.GetMCPServerOAuthToken(ctx, created.ID)
	if err != nil {
		t.Fatalf("GetMCPServerOAuthToken(fresh): %v", err)
	}
	if stored.NeedsReconnect || !slices.Equal(stored.AccessTokenEnc, []byte{1, 1, 1}) {
		t.Errorf("fresh token = %+v, want the new value and no flag", stored)
	}

	if err := repo.DeleteMCPServer(ctx, "docs"); err != nil {
		t.Fatalf("DeleteMCPServer: %v", err)
	}
	stored, err = repo.GetMCPServerOAuthToken(ctx, created.ID)
	if err != nil {
		t.Fatalf("GetMCPServerOAuthToken after delete: %v", err)
	}
	if stored != nil {
		t.Errorf("token after deleting the server = %+v, want it cascaded away", stored)
	}
}

func TestMCPServerRepositoryRejectsAStaleTokenGeneration(t *testing.T) {
	s, _ := seeded(t)
	repo := NewMCPServerRepository(s)
	ctx := context.Background()

	server := storedMCPServer("docs", "http://docs/mcp", nil, "search")
	server.AuthKind = types.MCPAuthOAuth
	created, err := repo.CreateMCPServer(ctx, server)
	if err != nil {
		t.Fatalf("CreateMCPServer: %v", err)
	}
	if created.AuthGeneration != 0 {
		t.Errorf("AuthGeneration = %d, want a new row at 0", created.AuthGeneration)
	}
	token := &types.MCPServerOAuthTokenRecord{
		ServerID: created.ID, AccessTokenEnc: []byte{1}, TokenURL: "https://auth/token",
		ClientID: "client-1", Scopes: []string{"read"},
	}
	if written, err := repo.SaveMCPServerOAuthToken(ctx, token); err != nil || !written {
		t.Fatalf("Save at generation 0 = %v, %v; want written", written, err)
	}

	updated, err := repo.UpdateMCPServer(ctx, &types.MCPServerRecord{
		Name: "docs", URL: "http://new/mcp", Tools: []string{"search"},
		AuthKind: types.MCPAuthOAuth, OAuthClientID: "client-1",
	}, true)
	if err != nil {
		t.Fatalf("UpdateMCPServer: %v", err)
	}
	if updated.AuthGeneration != 1 {
		t.Fatalf("AuthGeneration = %d, want the bump", updated.AuthGeneration)
	}

	token.AccessTokenEnc = []byte{2}
	if written, err := repo.SaveMCPServerOAuthToken(ctx, token); err != nil || written {
		t.Errorf("Save at the old generation = %v, %v; want ignored", written, err)
	}
	stored, err := repo.GetMCPServerOAuthToken(ctx, created.ID)
	if err != nil {
		t.Fatalf("GetMCPServerOAuthToken: %v", err)
	}
	if stored == nil || !slices.Equal(stored.AccessTokenEnc, []byte{1}) {
		t.Errorf("token = %+v, want the old one kept after a stale save", stored)
	}

	token.AuthGeneration = updated.AuthGeneration
	if written, err := repo.SaveMCPServerOAuthToken(ctx, token); err != nil || !written {
		t.Errorf("Save at the current generation = %v, %v; want written", written, err)
	}
}
