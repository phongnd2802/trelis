package service

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"github.com/google/uuid"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"

	"github.com/phongnd2802/trelis/internal/application/repository"
	"github.com/phongnd2802/trelis/internal/config"
	apperrors "github.com/phongnd2802/trelis/internal/errors"
	"github.com/phongnd2802/trelis/internal/logger"
	"github.com/phongnd2802/trelis/internal/types"
	"github.com/phongnd2802/trelis/internal/types/interfaces"
)

// serviceMCPRepo is an MCPServerRepository over a fixed list, with Delete
// controlled by present.
type serviceMCPRepo struct {
	interfaces.MCPServerRepository
	stored  []types.MCPServerRecord
	listErr error
	present bool
	deleted []string
}

func (r *serviceMCPRepo) ListMCPServers(context.Context) ([]types.MCPServerRecord, error) {
	return r.stored, r.listErr
}

func (r *serviceMCPRepo) CreateMCPServer(_ context.Context,
	server *types.MCPServerRecord,
) (*types.MCPServerRecord, error) {
	record := *server
	record.ID = uuid.New()
	return &record, nil
}

func (r *serviceMCPRepo) UpdateMCPServer(_ context.Context,
	server *types.MCPServerRecord,
) (*types.MCPServerRecord, error) {
	record := *server
	record.ID = uuid.New()
	return &record, nil
}

func (r *serviceMCPRepo) DeleteMCPServer(_ context.Context, name string) error {
	if !r.present {
		return repository.ErrMCPServerNotFound
	}
	r.deleted = append(r.deleted, name)
	return nil
}

// serviceMCPManager records the servers applied, the context each Apply saw
// and the names removed.
type serviceMCPManager struct {
	interfaces.MCPServerManager
	applied   []config.MCPServer
	applyErrs []error
	removed   []string
}

func (m *serviceMCPManager) Apply(ctx context.Context, server config.MCPServer) types.MCPConnectionStatus {
	m.applied = append(m.applied, server)
	m.applyErrs = append(m.applyErrs, ctx.Err())
	if ctx.Err() != nil {
		return types.MCPConnectionStatus{
			Failure: &types.MCPFailure{Cause: types.MCPFailureCanceled},
		}
	}
	return types.MCPConnectionStatus{Connected: true, MissingTools: []string{}}
}

func (m *serviceMCPManager) Remove(_ context.Context, name string) {
	m.removed = append(m.removed, name)
}

// mcpOperatorContext is an operator's request context.
func mcpOperatorContext() context.Context {
	return types.WithPrincipal(context.Background(), types.Principal{
		ID: uuid.Nil, Name: "root", Operator: true,
	})
}

// TestMCPServerServiceFailsClosedForANonOperator checks the service's own
// operator check, the one that keeps the routes closed if the router's
// middleware is ever missing: with no repository or manager wired at all, a
// non-operator must be refused before anything is looked up or dialled.
func TestMCPServerServiceFailsClosedForANonOperator(t *testing.T) {
	svc := NewMCPServerService(nil, nil, nil)
	ctx := types.WithPrincipal(context.Background(), types.Principal{
		ID:   uuid.Nil,
		Name: "alice",
	})
	calls := map[string]func() error{
		"list": func() error { _, err := svc.ListMCPServers(ctx); return err },
		"create": func() error {
			_, err := svc.CreateMCPServer(ctx, types.MCPServerCreate{
				Name: "docs", URL: "http://docs/mcp", Tools: []string{"search"},
			})
			return err
		},
		"update": func() error {
			_, err := svc.UpdateMCPServer(ctx, "docs", types.MCPServerUpdate{
				URL: "http://docs/mcp", Tools: []string{"search"},
			})
			return err
		},
		"delete": func() error { return svc.DeleteMCPServer(ctx, "docs") },
		"test": func() error {
			_, err := svc.TestMCPServer(ctx, types.MCPServerTestRequest{URL: "http://docs/mcp"})
			return err
		},
	}
	for name, call := range calls {
		t.Run(name, func(t *testing.T) {
			err := call()
			appErr, ok := apperrors.IsAppError(err)
			if !ok || appErr.Code != apperrors.ErrForbidden || appErr.HTTPCode != http.StatusForbidden {
				t.Errorf("%s as a non-operator = %v, want a 403 AppError", name, err)
			}
		})
	}
}

// TestMCPServerServiceLoadStoredSkipsAConfigName checks the startup order:
// stored servers are applied after the YAML ones, except one whose name the
// YAML block also uses, which is skipped with a warning and listed as a
// conflict.
func TestMCPServerServiceLoadStoredSkipsAConfigName(t *testing.T) {
	core, logs := observer.New(zapcore.WarnLevel)
	ctx := logger.WithContext(context.Background(), zap.New(core))
	repo := &serviceMCPRepo{stored: []types.MCPServerRecord{
		{Name: "alpha", URL: "http://alpha/mcp", Tools: []string{"a"}},
		{Name: "yaml", URL: "http://stored-yaml/mcp", Tools: []string{"y"}},
		{Name: "zeta", URL: "http://zeta/mcp", Tools: []string{"z"}},
	}}
	manager := &serviceMCPManager{}
	svc := NewMCPServerService(repo, manager,
		[]config.MCPServer{{Name: "yaml", Transport: config.MCPTransportHTTP}})

	if err := svc.LoadStoredMCPServers(ctx); err != nil {
		t.Fatalf("LoadStoredMCPServers: %v", err)
	}
	if len(manager.applied) != 2 || manager.applied[0].Name != "alpha" || manager.applied[1].Name != "zeta" {
		t.Fatalf("applied = %+v, want alpha then zeta with the YAML name skipped", manager.applied)
	}
	if manager.applied[0].Transport != config.MCPTransportHTTP ||
		manager.applied[0].URL != "http://alpha/mcp" ||
		len(manager.applied[0].Tools) != 1 || manager.applied[0].Tools[0] != "a" {
		t.Errorf("first applied = %+v, want the stored http entry", manager.applied[0])
	}

	entries := logs.FilterMessage("mcp: stored server conflicts with config").All()
	if len(entries) != 1 {
		t.Fatalf("conflict logs = %v, want one", entries)
	}
	fields := entries[0].ContextMap()
	if len(fields) != 1 || fields["server"] != "yaml" {
		t.Errorf("log fields = %v, want only the server name", fields)
	}

	repo.listErr = errors.New("db down")
	if err := svc.LoadStoredMCPServers(ctx); !errors.Is(err, repo.listErr) {
		t.Errorf("LoadStoredMCPServers with a list error = %v, want the repository error", err)
	}
	if len(manager.applied) != 2 {
		t.Errorf("applied after a list error = %+v, want no further server", manager.applied)
	}
}

// TestMCPServerServiceDeleteRemovesAStoredRowUnderAConfigName checks that a
// stored row a YAML entry shadows is still deletable, and that deleting it
// leaves the YAML server's manager entry untouched.
func TestMCPServerServiceDeleteRemovesAStoredRowUnderAConfigName(t *testing.T) {
	ctx := mcpOperatorContext()
	repo := &serviceMCPRepo{present: true}
	manager := &serviceMCPManager{}
	svc := NewMCPServerService(repo, manager,
		[]config.MCPServer{{Name: "yaml", Transport: config.MCPTransportHTTP}})

	if err := svc.DeleteMCPServer(ctx, "yaml"); err != nil {
		t.Fatalf("DeleteMCPServer(conflict row): %v", err)
	}
	if len(repo.deleted) != 1 || repo.deleted[0] != "yaml" {
		t.Errorf("deleted = %v, want the stored yaml row", repo.deleted)
	}
	if len(manager.removed) != 0 {
		t.Errorf("removed = %v, want the YAML server's entry untouched", manager.removed)
	}

	// With no stored row, a YAML name is read-only.
	repo.present = false
	err := svc.DeleteMCPServer(ctx, "yaml")
	if appErr, ok := apperrors.IsAppError(err); !ok || appErr.Code != apperrors.ErrConflict {
		t.Errorf("DeleteMCPServer(YAML name without a row) = %v, want a conflict", err)
	}
	if len(manager.removed) != 0 {
		t.Errorf("removed after the conflict = %v, want nothing", manager.removed)
	}

	// A stored name that is not in config does drop the manager entry.
	repo.present = true
	if err := svc.DeleteMCPServer(ctx, "docs"); err != nil {
		t.Fatalf("DeleteMCPServer(stored): %v", err)
	}
	if len(manager.removed) != 1 || manager.removed[0] != "docs" {
		t.Errorf("removed = %v, want docs", manager.removed)
	}
}

// TestMCPServerServiceAppliesDespiteACancelledRequest checks that a client
// disconnect during the dial does not retire a server whose row committed.
func TestMCPServerServiceAppliesDespiteACancelledRequest(t *testing.T) {
	cancelled, cancel := context.WithCancel(mcpOperatorContext())
	cancel()
	repo := &serviceMCPRepo{}
	manager := &serviceMCPManager{}
	svc := NewMCPServerService(repo, manager, nil)

	created, err := svc.CreateMCPServer(cancelled, types.MCPServerCreate{
		Name: "docs", URL: "http://docs/mcp", Tools: []string{"search"},
	})
	if err != nil {
		t.Fatalf("CreateMCPServer with a cancelled request: %v", err)
	}
	if created.Status != types.MCPStateConnected || created.LastError != nil {
		t.Errorf("created = %+v, want it connected despite the cancelled request", created)
	}
	updated, err := svc.UpdateMCPServer(cancelled, "docs", types.MCPServerUpdate{
		URL: "http://docs:9000/mcp", Tools: []string{"search"},
	})
	if err != nil {
		t.Fatalf("UpdateMCPServer with a cancelled request: %v", err)
	}
	if updated.Status != types.MCPStateConnected || updated.LastError != nil {
		t.Errorf("updated = %+v, want it connected despite the cancelled request", updated)
	}
	if len(manager.applyErrs) != 2 {
		t.Fatalf("Apply calls = %d, want create and update", len(manager.applyErrs))
	}
	for i, err := range manager.applyErrs {
		if err != nil {
			t.Errorf("Apply %d context error = %v, want the dial detached from the request", i, err)
		}
	}
}
