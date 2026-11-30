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
	return &types.MCPServerRecord{Name: name, URL: url, Timeout: timeout, Tools: tools}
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
		Name: "docs", URL: "http://docs-mcp:9000/mcp", Timeout: &newTimeout, Tools: []string{"search"},
	})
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

	if _, err := repo.UpdateMCPServer(ctx, storedMCPServer("missing", "http://missing/mcp", nil, "lookup")); !errors.Is(err, ErrMCPServerNotFound) {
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
