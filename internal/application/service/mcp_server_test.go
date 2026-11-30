package service

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"testing"
	"time"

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
// controlled by present, and an in-memory token row per server.
type serviceMCPRepo struct {
	interfaces.MCPServerRepository
	stored  []types.MCPServerRecord
	listErr error
	present bool
	deleted []string
	tokens  map[uuid.UUID]types.MCPServerOAuthTokenRecord
	// getErr, when set, makes GetMCPServer fail with it.
	getErr error
	// saveErr, when set, makes SaveMCPServerOAuthToken fail with it.
	saveErr error
	// markErr, when set, makes MarkMCPServerOAuthTokenNeedsReconnect fail.
	markErr error
	// ignoreGeneration makes SaveMCPServerOAuthToken write whatever the
	// generation, so a test can isolate the service's own guard.
	ignoreGeneration bool
}

func (r *serviceMCPRepo) withTokenState(server types.MCPServerRecord) types.MCPServerRecord {
	token, ok := r.tokens[server.ID]
	server.OAuthConnected = ok
	server.NeedsReconnect = ok && token.NeedsReconnect
	return server
}

func (r *serviceMCPRepo) ListMCPServers(context.Context) ([]types.MCPServerRecord, error) {
	if r.listErr != nil {
		return nil, r.listErr
	}
	servers := make([]types.MCPServerRecord, len(r.stored))
	for i, server := range r.stored {
		servers[i] = r.withTokenState(server)
	}
	return servers, nil
}

func (r *serviceMCPRepo) GetMCPServer(_ context.Context,
	name string,
) (*types.MCPServerRecord, error) {
	if r.getErr != nil {
		return nil, r.getErr
	}
	for _, server := range r.stored {
		if server.Name == name {
			server = r.withTokenState(server)
			return &server, nil
		}
	}
	return nil, repository.ErrMCPServerNotFound
}

func (r *serviceMCPRepo) CreateMCPServer(_ context.Context,
	server *types.MCPServerRecord,
) (*types.MCPServerRecord, error) {
	for _, existing := range r.stored {
		if existing.Name == server.Name {
			return nil, repository.ErrMCPServerExists
		}
	}
	record := *server
	if record.ID == uuid.Nil {
		record.ID = uuid.New()
	}
	r.stored = append(r.stored, record)
	return &record, nil
}

func (r *serviceMCPRepo) UpdateMCPServer(_ context.Context,
	server *types.MCPServerRecord, bumpAuthGeneration bool,
) (*types.MCPServerRecord, error) {
	for i, existing := range r.stored {
		if existing.Name != server.Name {
			continue
		}
		record := *server
		record.ID = existing.ID
		record.AuthGeneration = existing.AuthGeneration
		if bumpAuthGeneration {
			record.AuthGeneration++
		}
		r.stored[i] = record
		return &record, nil
	}
	return nil, repository.ErrMCPServerNotFound
}

func (r *serviceMCPRepo) DeleteMCPServer(_ context.Context, name string) error {
	for i, existing := range r.stored {
		if existing.Name != name {
			continue
		}
		r.stored = append(r.stored[:i], r.stored[i+1:]...)
		delete(r.tokens, existing.ID)
		return nil
	}
	if !r.present {
		return repository.ErrMCPServerNotFound
	}
	r.deleted = append(r.deleted, name)
	return nil
}

func (r *serviceMCPRepo) GetMCPServerOAuthToken(_ context.Context,
	serverID uuid.UUID,
) (*types.MCPServerOAuthTokenRecord, error) {
	token, ok := r.tokens[serverID]
	if !ok {
		return nil, nil
	}
	return &token, nil
}

func (r *serviceMCPRepo) SaveMCPServerOAuthToken(_ context.Context,
	token *types.MCPServerOAuthTokenRecord,
) (bool, error) {
	if r.saveErr != nil {
		return false, r.saveErr
	}
	for _, server := range r.stored {
		if server.ID != token.ServerID {
			continue
		}
		if !r.ignoreGeneration && server.AuthGeneration != token.AuthGeneration {
			continue
		}
		if r.tokens == nil {
			r.tokens = make(map[uuid.UUID]types.MCPServerOAuthTokenRecord)
		}
		r.tokens[token.ServerID] = *token
		return true, nil
	}
	return false, nil
}

func (r *serviceMCPRepo) DeleteMCPServerOAuthToken(_ context.Context, serverID uuid.UUID) error {
	delete(r.tokens, serverID)
	return nil
}

func (r *serviceMCPRepo) MarkMCPServerOAuthTokenNeedsReconnect(_ context.Context,
	serverID uuid.UUID,
) error {
	if r.markErr != nil {
		return r.markErr
	}
	token, ok := r.tokens[serverID]
	if !ok {
		return nil
	}
	token.NeedsReconnect = true
	r.tokens[serverID] = token
	return nil
}

// serviceMCPManager records the servers applied, the context each Apply saw
// and the names removed or failed.
type serviceMCPManager struct {
	interfaces.MCPServerManager
	applied   []config.MCPServer
	applyErrs []error
	removed   []string
	failed    []string
	statuses  map[string]types.MCPConnectionStatus
	tested    []config.MCPServer
	// delay holds Apply for that long, so a test can reach Connect's timer.
	delay time.Duration
}

func (m *serviceMCPManager) Apply(ctx context.Context, server config.MCPServer) types.MCPConnectionStatus {
	if m.delay > 0 {
		time.Sleep(m.delay)
	}
	m.applied = append(m.applied, server)
	m.applyErrs = append(m.applyErrs, ctx.Err())
	if ctx.Err() != nil {
		return types.MCPConnectionStatus{
			Failure: &types.MCPFailure{Cause: types.MCPFailureCanceled},
		}
	}
	if m.statuses != nil {
		if status, ok := m.statuses[server.Name]; ok {
			return status
		}
	}
	return types.MCPConnectionStatus{Connected: true, MissingTools: []string{}}
}

func (m *serviceMCPManager) Fail(_ context.Context, name, cause string,
	_ *types.MCPAuthOwner,
) {
	m.failed = append(m.failed, name+":"+cause)
	if m.statuses == nil {
		m.statuses = make(map[string]types.MCPConnectionStatus)
	}
	m.statuses[name] = types.MCPConnectionStatus{
		MissingTools: []string{},
		Failure:      &types.MCPFailure{Cause: cause},
	}
}

func (m *serviceMCPManager) Remove(_ context.Context, name string) {
	m.removed = append(m.removed, name)
}

func (m *serviceMCPManager) Test(_ context.Context,
	server config.MCPServer,
) ([]types.MCPToolInfo, *types.MCPFailure) {
	m.tested = append(m.tested, server)
	return nil, nil
}

func (m *serviceMCPManager) Statuses() map[string]types.MCPConnectionStatus {
	if m.statuses == nil {
		return map[string]types.MCPConnectionStatus{}
	}
	return m.statuses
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

// TestMCPServerServiceListsOfferedToolsOnlyForAConnectedServer checks the API
// item's offered_tools: the live session's sorted tools when connected, empty
// for any other status.
func TestMCPServerServiceListsOfferedToolsOnlyForAConnectedServer(t *testing.T) {
	repo := &serviceMCPRepo{stored: []types.MCPServerRecord{
		{Name: "docs", URL: "http://docs/mcp", Tools: []string{"search"}},
		{Name: "down", URL: "http://down/mcp", Tools: []string{"search"}},
	}}
	offered := []types.MCPToolInfo{
		{Name: "fetch", Description: "Fetch a page"},
		{Name: "search", Description: "Search the corpus"},
	}
	manager := &serviceMCPManager{statuses: map[string]types.MCPConnectionStatus{
		"docs": {Connected: true, MissingTools: []string{}, OfferedTools: offered},
		"down": {MissingTools: []string{}, Failure: &types.MCPFailure{Cause: types.MCPFailureTimeout}},
	}}
	svc := NewMCPServerService(repo, manager, nil)

	servers, err := svc.ListMCPServers(mcpOperatorContext())
	if err != nil {
		t.Fatalf("ListMCPServers: %v", err)
	}
	if len(servers) != 2 || servers[0].Name != "docs" || servers[1].Name != "down" {
		t.Fatalf("servers = %+v, want docs then down", servers)
	}
	if servers[0].Status != types.MCPStateConnected ||
		!slices.Equal(servers[0].OfferedTools, offered) {
		t.Errorf("docs = %+v, want connected with its offered tools", servers[0])
	}
	if len(servers[1].OfferedTools) != 0 {
		t.Errorf("down offered tools = %+v, want none for a failed server", servers[1].OfferedTools)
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
