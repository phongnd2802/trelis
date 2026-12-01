package router

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/phongnd2802/trelis/internal/application/repository"
	"github.com/phongnd2802/trelis/internal/application/service"
	"github.com/phongnd2802/trelis/internal/config"
	apperrors "github.com/phongnd2802/trelis/internal/errors"
	"github.com/phongnd2802/trelis/internal/handler"
	"github.com/phongnd2802/trelis/internal/secrets"
	"github.com/phongnd2802/trelis/internal/types"
	"github.com/phongnd2802/trelis/internal/types/interfaces"
)

// mcpRoot is the operator the MCP server routes are tested as.
var mcpRoot = types.Principal{
	ID:       uuid.MustParse("0190d2a8-0000-7000-8000-0000000000f1"),
	Name:     "root",
	Operator: true,
}

// stubMCPServers is an in-memory MCPServerRepository.
type stubMCPServers struct {
	servers map[string]types.MCPServerRecord
	tokens  map[uuid.UUID]types.MCPServerOAuthTokenRecord
}

func newStubMCPServers() *stubMCPServers {
	return &stubMCPServers{
		servers: make(map[string]types.MCPServerRecord),
		tokens:  make(map[uuid.UUID]types.MCPServerOAuthTokenRecord),
	}
}

func cloneMCPServerRecord(record types.MCPServerRecord) types.MCPServerRecord {
	record.Tools = slices.Clone(record.Tools)
	record.HeaderValueEnc = slices.Clone(record.HeaderValueEnc)
	record.OAuthClientSecretEnc = slices.Clone(record.OAuthClientSecretEnc)
	return record
}

// withTokenState copies the token row's state onto a record, as the SQL join
// does.
func (s *stubMCPServers) withTokenState(record types.MCPServerRecord) types.MCPServerRecord {
	token, ok := s.tokens[record.ID]
	record.OAuthConnected = ok
	record.NeedsReconnect = ok && token.NeedsReconnect
	return record
}

func (s *stubMCPServers) CreateMCPServer(_ context.Context,
	server *types.MCPServerRecord,
) (*types.MCPServerRecord, error) {
	if _, exists := s.servers[server.Name]; exists {
		return nil, repository.ErrMCPServerExists
	}
	record := cloneMCPServerRecord(*server)
	record.ID = uuid.New()
	record.CreatedAt, record.UpdatedAt = time.Now(), time.Now()
	s.servers[record.Name] = record
	return &record, nil
}

func (s *stubMCPServers) ListMCPServers(context.Context) ([]types.MCPServerRecord, error) {
	names := make([]string, 0, len(s.servers))
	for name := range s.servers {
		names = append(names, name)
	}
	slices.Sort(names)
	records := make([]types.MCPServerRecord, len(names))
	for i, name := range names {
		records[i] = s.withTokenState(cloneMCPServerRecord(s.servers[name]))
	}
	return records, nil
}

func (s *stubMCPServers) GetMCPServer(_ context.Context,
	name string,
) (*types.MCPServerRecord, error) {
	record, exists := s.servers[name]
	if !exists {
		return nil, repository.ErrMCPServerNotFound
	}
	record = s.withTokenState(cloneMCPServerRecord(record))
	return &record, nil
}

func (s *stubMCPServers) UpdateMCPServer(_ context.Context,
	server *types.MCPServerRecord, bumpAuthGeneration bool,
) (*types.MCPServerRecord, error) {
	record, exists := s.servers[server.Name]
	if !exists {
		return nil, repository.ErrMCPServerNotFound
	}
	if bumpAuthGeneration {
		record.AuthGeneration++
	}
	record.URL, record.Timeout = server.URL, server.Timeout
	record.Tools = slices.Clone(server.Tools)
	record.AuthKind = server.AuthKind
	record.HeaderName = server.HeaderName
	record.HeaderValueEnc = slices.Clone(server.HeaderValueEnc)
	record.OAuthClientID = server.OAuthClientID
	record.OAuthClientSecretEnc = slices.Clone(server.OAuthClientSecretEnc)
	record.UpdatedAt = time.Now()
	s.servers[server.Name] = record
	return &record, nil
}

func (s *stubMCPServers) DeleteMCPServer(_ context.Context, name string) error {
	record, exists := s.servers[name]
	if !exists {
		return repository.ErrMCPServerNotFound
	}
	delete(s.servers, name)
	delete(s.tokens, record.ID)
	return nil
}

func (s *stubMCPServers) GetMCPServerOAuthToken(_ context.Context,
	serverID uuid.UUID,
) (*types.MCPServerOAuthTokenRecord, error) {
	token, ok := s.tokens[serverID]
	if !ok {
		return nil, nil
	}
	return &token, nil
}

func (s *stubMCPServers) SaveMCPServerOAuthToken(_ context.Context,
	token *types.MCPServerOAuthTokenRecord,
) (bool, error) {
	record, ok := s.serversByID(token.ServerID)
	if !ok || record.AuthGeneration != token.AuthGeneration {
		return false, nil
	}
	s.tokens[token.ServerID] = *token
	return true, nil
}

func (s *stubMCPServers) serversByID(id uuid.UUID) (types.MCPServerRecord, bool) {
	for _, record := range s.servers {
		if record.ID == id {
			return record, true
		}
	}
	return types.MCPServerRecord{}, false
}

func (s *stubMCPServers) DeleteMCPServerOAuthToken(_ context.Context, serverID uuid.UUID) error {
	delete(s.tokens, serverID)
	return nil
}

func (s *stubMCPServers) MarkMCPServerOAuthTokenNeedsReconnect(_ context.Context,
	serverID uuid.UUID,
) error {
	token, ok := s.tokens[serverID]
	if !ok {
		return nil
	}
	token.NeedsReconnect = true
	s.tokens[serverID] = token
	return nil
}

// stubMCPManager records what the service applied and answers with the
// statuses the test set up.
type stubMCPManager struct {
	statuses    map[string]types.MCPConnectionStatus
	applied     []config.MCPServer
	removed     []string
	testResult  []types.MCPToolInfo
	testFailure *types.MCPFailure
	tested      []config.MCPServer
}

func newStubMCPManager() *stubMCPManager {
	return &stubMCPManager{statuses: make(map[string]types.MCPConnectionStatus)}
}

func (m *stubMCPManager) Apply(_ context.Context, server config.MCPServer) types.MCPConnectionStatus {
	m.applied = append(m.applied, server)
	if status, ok := m.statuses[server.Name]; ok {
		return status
	}
	status := types.MCPConnectionStatus{Connected: true, MissingTools: []string{}}
	m.statuses[server.Name] = status
	return status
}

func (m *stubMCPManager) Fail(_ context.Context, name, cause string,
	_ *types.MCPAuthOwner,
) {
	m.statuses[name] = types.MCPConnectionStatus{
		MissingTools: []string{},
		Failure:      &types.MCPFailure{Cause: cause},
	}
}

func (m *stubMCPManager) Remove(_ context.Context, name string) {
	m.removed = append(m.removed, name)
	delete(m.statuses, name)
}

func (m *stubMCPManager) Statuses() map[string]types.MCPConnectionStatus {
	statuses := make(map[string]types.MCPConnectionStatus, len(m.statuses))
	for name, status := range m.statuses {
		statuses[name] = status
	}
	return statuses
}

func (m *stubMCPManager) Test(_ context.Context,
	server config.MCPServer,
) ([]types.MCPToolInfo, *types.MCPFailure) {
	m.tested = append(m.tested, server)
	return m.testResult, m.testFailure
}

func (m *stubMCPManager) Close() {}

var _ interfaces.MCPServerRepository = (*stubMCPServers)(nil)
var _ interfaces.MCPServerManager = (*stubMCPManager)(nil)

// newMCPServerRouter is the router on one real MCP server service over the
// stubs, with the other routes unmounted because these tests never call them.
func newMCPServerRouter(svc interfaces.MCPServerService) http.Handler {
	me := handler.NewPrincipalHandler(service.NewPrincipalService(nil, nil, nil))
	return New(Readiness{}, keyring{"trelis_root": mcpRoot, "trelis_alice": alice}, me,
		nil, nil, nil, nil, nil, nil, nil, handler.NewMCPServerHandler(svc), false)
}

// mcpService builds the real service over the stubs and the YAML entries.
func mcpService(t *testing.T, repo interfaces.MCPServerRepository,
	manager interfaces.MCPServerManager, configured ...config.MCPServer,
) interfaces.MCPServerService {
	t.Helper()
	return service.NewMCPServerService(repo, manager, configured)
}

// doJSON sends one JSON request, with a body when body is not empty.
func doJSON(t *testing.T, h http.Handler, method, path, body, authorization string) *httptest.ResponseRecorder {
	t.Helper()
	var req *http.Request
	if body == "" {
		req = httptest.NewRequest(method, path, nil)
	} else {
		req = httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
	}
	if authorization != "" {
		req.Header.Set("Authorization", authorization)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

// mcpServerItem decodes the data of one MCP server response.
func mcpServerItem(t *testing.T, rec *httptest.ResponseRecorder) types.MCPServer {
	t.Helper()
	var item types.MCPServer
	if err := json.Unmarshal(decode(t, rec).Data, &item); err != nil {
		t.Fatalf("data in %s is not an MCP server: %v", rec.Body, err)
	}
	return item
}

func TestMCPServerRoutesNeedAKey(t *testing.T) {
	h := newMCPServerRouter(mcpService(t, newStubMCPServers(), newStubMCPManager()))
	for _, tc := range []struct{ method, path, body string }{
		{http.MethodGet, "/mcp-servers", ""},
		{http.MethodPost, "/mcp-servers", `{}`},
		{http.MethodPost, "/mcp-servers/test", `{}`},
		{http.MethodPost, "/mcp-servers/docs/oauth/connect", ``},
		{http.MethodPut, "/mcp-servers/docs", `{}`},
		{http.MethodDelete, "/mcp-servers/docs", ""},
		{http.MethodPatch, "/mcp-servers", `{}`},
	} {
		if rec := doJSON(t, h, tc.method, tc.path, tc.body, ""); rec.Code != http.StatusUnauthorized {
			t.Errorf("%s %s without a key = %d, want 401", tc.method, tc.path, rec.Code)
		}
	}
}

func TestANonOperatorGetsTheUnknownRoute404OnEveryMCPServerRoute(t *testing.T) {
	// A service that fails the test if it is ever reached proves the
	// middleware hides the routes before a body is parsed or a name looked up.
	h := newMCPServerRouter(panicMCPServers{})
	unknown := doJSON(t, h, http.MethodGet, "/nope", "", "Bearer trelis_alice")
	if unknown.Code != http.StatusNotFound {
		t.Fatalf("GET /nope = %d, want 404", unknown.Code)
	}

	for _, tc := range []struct{ method, path, body string }{
		{http.MethodGet, "/mcp-servers", ""},
		{http.MethodPost, "/mcp-servers", `{"name":"docs","url":"http://mcp","tools":["a"]}`},
		{http.MethodPost, "/mcp-servers/test", `{"url":"http://mcp"}`},
		{http.MethodPost, "/mcp-servers/docs/oauth/connect", ``},
		{http.MethodPut, "/mcp-servers/docs", `{"url":"http://mcp","tools":["a"]}`},
		{http.MethodDelete, "/mcp-servers/docs", ""},
		{http.MethodGet, "/mcp-servers/docs/extra", ""},
		{http.MethodPatch, "/mcp-servers", `{}`},
		{http.MethodGet, "/mcp-servers/docs", ""},
		{http.MethodGet, "/mcp-servers/test", ""},
	} {
		rec := doJSON(t, h, tc.method, tc.path, tc.body, "Bearer trelis_alice")
		if rec.Code != http.StatusNotFound {
			t.Errorf("%s %s as a non-operator = %d %s, want 404", tc.method, tc.path, rec.Code, rec.Body)
			continue
		}
		if rec.Body.String() != unknown.Body.String() {
			t.Errorf("%s %s body = %q, want the unknown route's %q",
				tc.method, tc.path, rec.Body, unknown.Body)
		}
		if got, want := rec.Header().Get("Content-Type"), unknown.Header().Get("Content-Type"); got != want {
			t.Errorf("%s %s Content-Type = %q, want %q", tc.method, tc.path, got, want)
		}
		if strings.Contains(rec.Body.String(), `"error"`) {
			t.Errorf("%s %s body = %s, want no JSON error envelope", tc.method, tc.path, rec.Body)
		}
	}

	// An unknown sub-path is a plain unknown route whatever the caller's flag.
	unknownAsOperator := doJSON(t, h, http.MethodGet, "/mcp-servers/docs/extra", "", "Bearer trelis_root")
	if unknownAsOperator.Code != http.StatusNotFound || unknownAsOperator.Body.String() != unknown.Body.String() {
		t.Errorf("an operator's unknown sub-path = %d %q, want the unknown route's 404",
			unknownAsOperator.Code, unknownAsOperator.Body)
	}

	// An operator keeps the 405 for a method the route does not serve.
	for _, path := range []string{"/mcp-servers", "/mcp-servers/docs"} {
		rec := doJSON(t, h, http.MethodPatch, path, `{}`, "Bearer trelis_root")
		if rec.Code != http.StatusMethodNotAllowed {
			t.Errorf("an operator's PATCH %s = %d %s, want 405", path, rec.Code, rec.Body)
		}
	}
}

// panicMCPServers is an MCPServerService that fails the test when a route
// reaches it, so a middleware test can prove the handler never ran.
type panicMCPServers struct{}

func (panicMCPServers) ListMCPServers(context.Context) ([]types.MCPServer, error) {
	panic("the MCP server list route was reached")
}

func (panicMCPServers) CreateMCPServer(context.Context, types.MCPServerCreate) (*types.MCPServer, error) {
	panic("the MCP server create route was reached")
}

func (panicMCPServers) UpdateMCPServer(context.Context, string, types.MCPServerUpdate) (*types.MCPServer, error) {
	panic("the MCP server update route was reached")
}

func (panicMCPServers) DeleteMCPServer(context.Context, string) error {
	panic("the MCP server delete route was reached")
}

func (panicMCPServers) TestMCPServer(context.Context, types.MCPServerTestRequest) (*types.MCPServerTestResult, error) {
	panic("the MCP server test route was reached")
}

func (panicMCPServers) LoadStoredMCPServers(context.Context) error {
	panic("the MCP server startup load was reached")
}

func (panicMCPServers) ConnectMCPServer(context.Context, string) (*types.MCPServerConnectResult, error) {
	panic("the MCP OAuth connect route was reached")
}

func (panicMCPServers) CompleteMCPOAuth(context.Context, types.MCPOAuthCallback) error {
	panic("the MCP OAuth callback route was reached")
}

func TestAnOperatorCreatesListsUpdatesAndDeletesAnMCPServer(t *testing.T) {
	repo := newStubMCPServers()
	manager := newStubMCPManager()
	yaml := config.MCPServer{
		Name: "yaml", Transport: config.MCPTransportHTTP,
		URL: "http://yaml-mcp/mcp", Tools: []string{"search"},
	}
	manager.statuses["yaml"] = types.MCPConnectionStatus{
		Connected: true, MissingTools: []string{"missing_one"},
		OfferedTools: []types.MCPToolInfo{
			{Name: "search", Description: "Search the yaml corpus"},
		},
	}
	offeredDocs := []types.MCPToolInfo{
		{Name: "fetch", Description: "Fetch a page"},
		{Name: "search", Description: "Search the docs corpus"},
	}
	manager.statuses["docs"] = types.MCPConnectionStatus{
		Connected: true, MissingTools: []string{}, OfferedTools: offeredDocs,
	}
	h := newMCPServerRouter(mcpService(t, repo, manager, yaml))

	created := doJSON(t, h, http.MethodPost, "/mcp-servers",
		`{"name":"docs","url":"http://docs-mcp:8000/mcp","tools":["search","fetch"],"timeout":"5s"}`,
		"Bearer trelis_root")
	if created.Code != http.StatusCreated {
		t.Fatalf("POST /mcp-servers = %d %s, want 201", created.Code, created.Body)
	}
	item := mcpServerItem(t, created)
	if item.Name != "docs" || item.Source != types.MCPServerSourceAPI ||
		item.Transport != config.MCPTransportHTTP || item.URL != "http://docs-mcp:8000/mcp" ||
		item.Timeout != "5s" || !slices.Equal(item.Tools, []string{"search", "fetch"}) ||
		item.Status != types.MCPStateConnected || len(item.MissingTools) != 0 || item.LastError != nil ||
		!slices.Equal(item.OfferedTools, offeredDocs) {
		t.Errorf("created item = %+v, want the stored http server with its offered tools", item)
	}
	if len(manager.applied) != 1 || manager.applied[0].Name != "docs" ||
		manager.applied[0].Timeout == nil || *manager.applied[0].Timeout != 5*time.Second {
		t.Errorf("applied = %+v, want docs with its 5s timeout", manager.applied)
	}

	listed := doJSON(t, h, http.MethodGet, "/mcp-servers", "", "Bearer trelis_root")
	if listed.Code != http.StatusOK {
		t.Fatalf("GET /mcp-servers = %d %s, want 200", listed.Code, listed.Body)
	}
	var items []types.MCPServer
	if err := json.Unmarshal(decode(t, listed).Data, &items); err != nil {
		t.Fatalf("data in %s is not a list of MCP servers: %v", listed.Body, err)
	}
	if len(items) != 2 || items[0].Name != "yaml" || items[0].Source != types.MCPServerSourceConfig ||
		items[1].Name != "docs" || items[1].Source != types.MCPServerSourceAPI {
		t.Fatalf("list = %+v, want the YAML server then the stored one", items)
	}
	if items[0].URL != "http://yaml-mcp/mcp" || items[0].Status != types.MCPStateConnected ||
		!slices.Equal(items[0].MissingTools, []string{"missing_one"}) ||
		!slices.Equal(items[0].OfferedTools, manager.statuses["yaml"].OfferedTools) {
		t.Errorf("yaml item = %+v, want its url, status, missing tool and offered tools", items[0])
	}
	if !slices.Equal(items[1].OfferedTools, offeredDocs) {
		t.Errorf("stored item offered tools = %+v, want the connected server's tools", items[1].OfferedTools)
	}
	if strings.Contains(listed.Body.String(), `"command"`) || strings.Contains(listed.Body.String(), `"args"`) {
		t.Errorf("list body = %s, want no command or args", listed.Body)
	}
	if !strings.Contains(listed.Body.String(), `"offered_tools"`) {
		t.Errorf("list body = %s, want offered_tools on every item", listed.Body)
	}

	// A save that fails to connect keeps the server but offers no tools.
	manager.statuses["docs"] = types.MCPConnectionStatus{
		MissingTools: []string{},
		Failure:      &types.MCPFailure{Cause: types.MCPFailureTimeout},
	}

	updated := doJSON(t, h, http.MethodPut, "/mcp-servers/docs",
		`{"url":"http://docs-mcp:9000/mcp","tools":["lookup"]}`, "Bearer trelis_root")
	if updated.Code != http.StatusOK {
		t.Fatalf("PUT /mcp-servers/docs = %d %s, want 200", updated.Code, updated.Body)
	}
	item = mcpServerItem(t, updated)
	if item.URL != "http://docs-mcp:9000/mcp" || item.Timeout != "30s" ||
		!slices.Equal(item.Tools, []string{"lookup"}) {
		t.Errorf("updated item = %+v, want the new endpoint, default timeout and tools", item)
	}
	if item.Status != types.MCPStateFailed || item.LastError == nil ||
		item.LastError.Cause != types.MCPFailureTimeout || len(item.OfferedTools) != 0 {
		t.Errorf("updated item = %+v, want failed with no offered tools", item)
	}
	if !strings.Contains(updated.Body.String(), `"offered_tools":[]`) {
		t.Errorf("updated body = %s, want offered_tools as an empty list", updated.Body)
	}
	if len(manager.applied) != 2 || manager.applied[1].URL != "http://docs-mcp:9000/mcp" ||
		manager.applied[1].Timeout != nil {
		t.Errorf("applied after update = %+v, want the new endpoint with the default timeout", manager.applied)
	}

	deleted := doJSON(t, h, http.MethodDelete, "/mcp-servers/docs", "", "Bearer trelis_root")
	if deleted.Code != http.StatusNoContent {
		t.Fatalf("DELETE /mcp-servers/docs = %d %s, want 204", deleted.Code, deleted.Body)
	}
	if !slices.Equal(manager.removed, []string{"docs"}) {
		t.Errorf("removed = %v, want docs", manager.removed)
	}
	missing := doJSON(t, h, http.MethodDelete, "/mcp-servers/docs", "", "Bearer trelis_root")
	if missing.Code != http.StatusNotFound {
		t.Errorf("DELETE an unknown name = %d %s, want 404", missing.Code, missing.Body)
	}
	if e := decode(t, missing).Error; e == nil || e.Code != int(apperrors.ErrNotFound) {
		t.Errorf("error = %+v, want the not-found code", e)
	}
	missingUpdate := doJSON(t, h, http.MethodPut, "/mcp-servers/docs",
		`{"url":"http://docs/mcp","tools":["lookup"]}`, "Bearer trelis_root")
	if missingUpdate.Code != http.StatusNotFound {
		t.Errorf("PUT an unknown name = %d %s, want 404", missingUpdate.Code, missingUpdate.Body)
	}
	if e := decode(t, missingUpdate).Error; e == nil || e.Code != int(apperrors.ErrNotFound) {
		t.Errorf("error = %+v, want the not-found code", e)
	}
}

func TestTheMCPListOmitsAStdioServersURLAndCommand(t *testing.T) {
	repo := newStubMCPServers()
	manager := newStubMCPManager()
	stdio := config.MCPServer{
		Name: "local", Transport: config.MCPTransportStdio,
		Command: "uvx", Args: []string{"mcp-server"}, Tools: []string{"fetch"},
	}
	manager.statuses["local"] = types.MCPConnectionStatus{Connected: true}
	h := newMCPServerRouter(mcpService(t, repo, manager, stdio))

	rec := doJSON(t, h, http.MethodGet, "/mcp-servers", "", "Bearer trelis_root")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /mcp-servers = %d %s, want 200", rec.Code, rec.Body)
	}
	var items []types.MCPServer
	if err := json.Unmarshal(decode(t, rec).Data, &items); err != nil {
		t.Fatalf("data = %s: %v", rec.Body, err)
	}
	if len(items) != 1 || items[0].Transport != config.MCPTransportStdio ||
		items[0].URL != "" || items[0].Source != types.MCPServerSourceConfig ||
		items[0].Status != types.MCPStateConnected {
		t.Errorf("items = %+v, want the connected stdio server with no url", items)
	}
	for _, field := range []string{`"url"`, `"command"`, `"args"`} {
		if strings.Contains(rec.Body.String(), field) {
			t.Errorf("list body = %s, want no %s", rec.Body, field)
		}
	}
}

func TestMCPServerNamesInConfigAreAConflict(t *testing.T) {
	repo := newStubMCPServers()
	manager := newStubMCPManager()
	yaml := config.MCPServer{Name: "yaml", Transport: config.MCPTransportHTTP,
		URL: "http://yaml-mcp/mcp", Tools: []string{"search"}}
	manager.statuses["yaml"] = types.MCPConnectionStatus{Connected: true}
	h := newMCPServerRouter(mcpService(t, repo, manager, yaml))

	for _, tc := range []struct {
		name   string
		method string
		path   string
		body   string
	}{
		{"create", http.MethodPost, "/mcp-servers",
			`{"name":"yaml","url":"http://other/mcp","tools":["search"]}`},
		{"update", http.MethodPut, "/mcp-servers/yaml", `{"url":"http://other/mcp","tools":["search"]}`},
		{"delete", http.MethodDelete, "/mcp-servers/yaml", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := doJSON(t, h, tc.method, tc.path, tc.body, "Bearer trelis_root")
			if rec.Code != http.StatusConflict {
				t.Fatalf("%s %s = %d %s, want 409", tc.method, tc.path, rec.Code, rec.Body)
			}
			if e := decode(t, rec).Error; e == nil || e.Code != int(apperrors.ErrConflict) ||
				!strings.Contains(e.Message, "defined in config") {
				t.Errorf("error = %+v, want the config-conflict message", e)
			}
		})
	}
	if len(manager.applied) != 0 || len(manager.removed) != 0 {
		t.Errorf("applied = %v, removed = %v; want the config entry untouched", manager.applied, manager.removed)
	}

	// A stored name is taken too.
	created := doJSON(t, h, http.MethodPost, "/mcp-servers",
		`{"name":"docs","url":"http://docs/mcp","tools":["search"]}`, "Bearer trelis_root")
	if created.Code != http.StatusCreated {
		t.Fatalf("first create = %d %s, want 201", created.Code, created.Body)
	}
	duplicate := doJSON(t, h, http.MethodPost, "/mcp-servers",
		`{"name":"docs","url":"http://other/mcp","tools":["search"]}`, "Bearer trelis_root")
	if duplicate.Code != http.StatusConflict {
		t.Errorf("duplicate create = %d %s, want 409", duplicate.Code, duplicate.Body)
	}
	if e := decode(t, duplicate).Error; e == nil || e.Code != int(apperrors.ErrConflict) {
		t.Errorf("duplicate error = %+v, want the conflict code", e)
	}
}

func TestAMCPBodyCannotCreateAStdioServer(t *testing.T) {
	repo := newStubMCPServers()
	manager := newStubMCPManager()
	h := newMCPServerRouter(mcpService(t, repo, manager))

	for _, tc := range []struct {
		name   string
		method string
		path   string
		body   string
	}{
		{"create with transport", http.MethodPost, "/mcp-servers",
			`{"name":"docs","url":"http://docs/mcp","tools":["a"],"transport":"stdio"}`},
		{"create with command", http.MethodPost, "/mcp-servers",
			`{"name":"docs","url":"http://docs/mcp","tools":["a"],"command":"uvx"}`},
		{"update with args", http.MethodPut, "/mcp-servers/docs",
			`{"url":"http://docs/mcp","tools":["a"],"args":["mcp-server"]}`},
		{"update with name", http.MethodPut, "/mcp-servers/docs",
			`{"name":"other","url":"http://docs/mcp","tools":["a"]}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := doJSON(t, h, tc.method, tc.path, tc.body, "Bearer trelis_root")
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("%s = %d %s, want 400", tc.body, rec.Code, rec.Body)
			}
			if e := decode(t, rec).Error; e == nil || e.Code != int(apperrors.ErrValidation) {
				t.Errorf("error = %+v, want the validation code", e)
			}
		})
	}
	if len(repo.servers) != 0 || len(manager.applied) != 0 {
		t.Errorf("stored = %v, applied = %v; want no server created", repo.servers, manager.applied)
	}
}

func TestMCPValidationFailuresAre400(t *testing.T) {
	repo := newStubMCPServers()
	manager := newStubMCPManager()
	h := newMCPServerRouter(mcpService(t, repo, manager))

	for _, tc := range []struct {
		name string
		body string
		want string
	}{
		{"missing name", `{"url":"http://docs/mcp","tools":["a"]}`, "name is required"},
		{"invalid name", `{"name":"bad name","url":"http://docs/mcp","tools":["a"]}`, "must match"},
		{"double underscore name", `{"name":"a__b","url":"http://docs/mcp","tools":["a"]}`, `must not contain "__"`},
		{"missing url", `{"name":"docs","tools":["a"]}`, "url is required"},
		{"relative url", `{"name":"docs","url":"/mcp","tools":["a"]}`, "absolute http(s) URL"},
		{"no tools", `{"name":"docs","url":"http://docs/mcp","tools":[]}`, "must list at least one tool"},
		{"duplicate tool", `{"name":"docs","url":"http://docs/mcp","tools":["a","a"]}`, "listed twice"},
		{"bad timeout", `{"name":"docs","url":"http://docs/mcp","tools":["a"],"timeout":"soon"}`, "Go duration"},
		{"zero timeout", `{"name":"docs","url":"http://docs/mcp","tools":["a"],"timeout":"0s"}`, "greater than 0"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := doJSON(t, h, http.MethodPost, "/mcp-servers", tc.body, "Bearer trelis_root")
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("POST = %d %s, want 400", rec.Code, rec.Body)
			}
			e := decode(t, rec).Error
			if e == nil || e.Code != int(apperrors.ErrValidation) || !strings.Contains(e.Message, tc.want) {
				t.Errorf("error = %+v, want the validation code and %q", e, tc.want)
			}
		})
	}
	if len(repo.servers) != 0 {
		t.Errorf("stored = %v, want no invalid server", repo.servers)
	}
}

func TestAFailedConnectionStillStoresTheMCPServer(t *testing.T) {
	repo := newStubMCPServers()
	manager := newStubMCPManager()
	manager.statuses["docs"] = types.MCPConnectionStatus{
		Failure: &types.MCPFailure{Cause: types.MCPFailureServerError, Code: -32603},
	}
	h := newMCPServerRouter(mcpService(t, repo, manager))

	rec := doJSON(t, h, http.MethodPost, "/mcp-servers",
		`{"name":"docs","url":"http://docs/mcp","tools":["search"]}`, "Bearer trelis_root")
	if rec.Code != http.StatusCreated {
		t.Fatalf("POST = %d %s, want the row stored with 201", rec.Code, rec.Body)
	}
	item := mcpServerItem(t, rec)
	if item.Status != types.MCPStateFailed || item.LastError == nil ||
		item.LastError.Cause != types.MCPFailureServerError || item.LastError.Code != -32603 {
		t.Errorf("item = %+v, want failed with the classified cause", item)
	}
	if _, stored := repo.servers["docs"]; !stored {
		t.Error("the server was not stored")
	}
}

func TestTheMCPListReportsAStoredServerThatConflictsWithConfig(t *testing.T) {
	repo := newStubMCPServers()
	manager := newStubMCPManager()
	timeout := 5 * time.Second
	repo.servers["docs"] = types.MCPServerRecord{
		ID: uuid.New(), Name: "docs", URL: "http://stored/mcp", Timeout: &timeout, Tools: []string{"a"},
	}
	yaml := config.MCPServer{Name: "docs", Transport: config.MCPTransportHTTP,
		URL: "http://yaml/mcp", Tools: []string{"search"}}
	manager.statuses["docs"] = types.MCPConnectionStatus{Connected: true}
	h := newMCPServerRouter(mcpService(t, repo, manager, yaml))

	rec := doJSON(t, h, http.MethodGet, "/mcp-servers", "", "Bearer trelis_root")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET = %d %s, want 200", rec.Code, rec.Body)
	}
	var items []types.MCPServer
	if err := json.Unmarshal(decode(t, rec).Data, &items); err != nil {
		t.Fatalf("data = %s: %v", decode(t, rec).Data, err)
	}
	if len(items) != 2 || items[0].Source != types.MCPServerSourceConfig ||
		items[0].Status != types.MCPStateConnected ||
		items[1].Source != types.MCPServerSourceAPI || items[1].Status != types.MCPStateConflict ||
		items[1].URL != "http://stored/mcp" {
		t.Errorf("list = %+v, want the YAML server connected and the stored one a conflict", items)
	}

	// The stored row can still be deleted, and the YAML server's manager entry
	// stays untouched.
	deleted := doJSON(t, h, http.MethodDelete, "/mcp-servers/docs", "", "Bearer trelis_root")
	if deleted.Code != http.StatusNoContent {
		t.Fatalf("DELETE the conflicting row = %d %s, want 204", deleted.Code, deleted.Body)
	}
	if _, stored := repo.servers["docs"]; stored {
		t.Error("the conflicting stored row was not deleted")
	}
	if len(manager.removed) != 0 {
		t.Errorf("removed = %v, want the YAML server's entry untouched", manager.removed)
	}
	after := doJSON(t, h, http.MethodGet, "/mcp-servers", "", "Bearer trelis_root")
	var remaining []types.MCPServer
	if err := json.Unmarshal(decode(t, after).Data, &remaining); err != nil {
		t.Fatalf("data = %s: %v", decode(t, after).Data, err)
	}
	if len(remaining) != 1 || remaining[0].Name != "docs" ||
		remaining[0].Source != types.MCPServerSourceConfig || remaining[0].Status != types.MCPStateConnected {
		t.Errorf("list after delete = %+v, want only the connected YAML server", remaining)
	}
	again := doJSON(t, h, http.MethodDelete, "/mcp-servers/docs", "", "Bearer trelis_root")
	if again.Code != http.StatusConflict {
		t.Errorf("DELETE a YAML name with no stored row = %d %s, want 409", again.Code, again.Body)
	}
}

func TestMCPTestConnectionAnswersTheOfferedTools(t *testing.T) {
	repo := newStubMCPServers()
	manager := newStubMCPManager()
	manager.testResult = []types.MCPToolInfo{
		{Name: "fetch", Description: "Fetch a page."},
		{Name: "search", Description: "Search."},
	}
	h := newMCPServerRouter(mcpService(t, repo, manager))

	rec := doJSON(t, h, http.MethodPost, "/mcp-servers/test",
		`{"url":"http://docs-mcp:8000/mcp","timeout":"5s"}`, "Bearer trelis_root")
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /mcp-servers/test = %d %s, want 200", rec.Code, rec.Body)
	}
	var result types.MCPServerTestResult
	if err := json.Unmarshal(decode(t, rec).Data, &result); err != nil {
		t.Fatalf("data in %s is not a test result: %v", rec.Body, err)
	}
	if !slices.Equal(result.Tools, manager.testResult) {
		t.Errorf("tools = %+v, want the offered tools", result.Tools)
	}
	if len(manager.tested) != 1 || manager.tested[0].URL != "http://docs-mcp:8000/mcp" ||
		manager.tested[0].Timeout == nil || *manager.tested[0].Timeout != 5*time.Second {
		t.Errorf("tested = %+v, want the request's url and timeout", manager.tested)
	}
	if len(manager.applied) != 0 || len(repo.servers) != 0 {
		t.Errorf("applied = %v, stored = %v; want a test connection to store nothing",
			manager.applied, repo.servers)
	}

	// An unreachable server names only the classified cause.
	manager.testFailure = &types.MCPFailure{Cause: types.MCPFailureTransport}
	failed := doJSON(t, h, http.MethodPost, "/mcp-servers/test",
		`{"url":"http://docs-mcp:8000/mcp"}`, "Bearer trelis_root")
	if failed.Code != http.StatusBadGateway {
		t.Fatalf("a failed test = %d %s, want 502", failed.Code, failed.Body)
	}
	e := decode(t, failed).Error
	if e == nil || e.Code != int(apperrors.ErrBadGateway) ||
		e.Message != "could not connect to the MCP server: transport" {
		t.Errorf("error = %+v, want the fixed message with the cause", e)
	}

	manager.testFailure = &types.MCPFailure{Cause: types.MCPFailureServerError, Code: -32603}
	failed = doJSON(t, h, http.MethodPost, "/mcp-servers/test",
		`{"url":"http://docs-mcp:8000/mcp"}`, "Bearer trelis_root")
	if e := decode(t, failed).Error; e == nil ||
		e.Message != "could not connect to the MCP server: server_error (code -32603)" {
		t.Errorf("error = %+v, want the cause and numeric code", e)
	}

	manager.tested = nil
	invalid := doJSON(t, h, http.MethodPost, "/mcp-servers/test",
		`{"url":"/mcp"}`, "Bearer trelis_root")
	if invalid.Code != http.StatusBadRequest {
		t.Errorf("an invalid test url = %d %s, want 400", invalid.Code, invalid.Body)
	}
	if len(manager.tested) != 0 {
		t.Errorf("tested = %+v, want no dial for an invalid url", manager.tested)
	}
}

// mcpAuthRouter is the MCP routes over the stubs with a secret box and a
// public URL, so the auth bodies can be exercised end to end.
func mcpAuthRouter(t *testing.T, repo interfaces.MCPServerRepository,
	manager interfaces.MCPServerManager, configured ...config.MCPServer,
) http.Handler {
	t.Helper()
	box, err := secrets.New(bytes.Repeat([]byte{7}, secrets.KeySize))
	if err != nil {
		t.Fatalf("secrets.New: %v", err)
	}
	return newMCPServerRouter(service.NewMCPServerService(repo, manager, configured,
		service.WithMCPServerSecrets(box),
		service.WithMCPServerPublicURL("https://trelis.example.com")))
}

func TestASecretIsWriteOnlyInEveryMCPServerResponse(t *testing.T) {
	const (
		headerSecret = "Bearer header-marker-5e1a"
		clientSecret = "client-marker-8b3c"
	)
	repo := newStubMCPServers()
	manager := newStubMCPManager()
	h := mcpAuthRouter(t, repo, manager)

	created := doJSON(t, h, http.MethodPost, "/mcp-servers",
		`{"name":"docs","url":"http://docs/mcp","tools":["search"],`+
			`"auth":{"kind":"header","header_name":"Authorization","header_value":"`+headerSecret+`"}}`,
		"Bearer trelis_root")
	if created.Code != http.StatusCreated {
		t.Fatalf("POST with a header = %d %s, want 201", created.Code, created.Body)
	}
	if strings.Contains(created.Body.String(), headerSecret) {
		t.Errorf("create body = %s, want the secret left out", created.Body)
	}
	item := mcpServerItem(t, created)
	if item.Auth.Kind != types.MCPAuthHeader || item.Auth.HeaderName != "Authorization" ||
		!item.Auth.HeaderValueSet || item.Auth.ClientSecretSet {
		t.Errorf("auth = %+v, want the header marked set", item.Auth)
	}

	oauth := doJSON(t, h, http.MethodPost, "/mcp-servers",
		`{"name":"oauth","url":"http://oauth/mcp","tools":["search"],`+
			`"auth":{"kind":"oauth","client_id":"client-1","client_secret":"`+clientSecret+`"}}`,
		"Bearer trelis_root")
	if oauth.Code != http.StatusCreated {
		t.Fatalf("POST with oauth = %d %s, want 201", oauth.Code, oauth.Body)
	}
	if strings.Contains(oauth.Body.String(), clientSecret) {
		t.Errorf("create body = %s, want the secret left out", oauth.Body)
	}
	item = mcpServerItem(t, oauth)
	if item.Auth.Kind != types.MCPAuthOAuth || item.Auth.ClientID != "client-1" ||
		!item.Auth.ClientSecretSet || item.Auth.HeaderValueSet || item.Auth.OAuthConnected {
		t.Errorf("auth = %+v, want the client marked set and no token", item.Auth)
	}

	listed := doJSON(t, h, http.MethodGet, "/mcp-servers", "", "Bearer trelis_root")
	if listed.Code != http.StatusOK {
		t.Fatalf("GET = %d %s, want 200", listed.Code, listed.Body)
	}
	for _, secret := range []string{headerSecret, clientSecret} {
		if strings.Contains(listed.Body.String(), secret) {
			t.Errorf("list body = %s, want %q left out", listed.Body, secret)
		}
	}
}

func TestAWrongStaticHeaderIsUnauthorizedInTheTestConnection(t *testing.T) {
	repo := newStubMCPServers()
	manager := newStubMCPManager()
	manager.testFailure = &types.MCPFailure{Cause: types.MCPFailureUnauthorized}
	h := mcpAuthRouter(t, repo, manager)

	rec := doJSON(t, h, http.MethodPost, "/mcp-servers/test",
		`{"url":"http://docs/mcp","auth":{"kind":"header","header_name":"X-API-Key","header_value":"wrong"}}`,
		"Bearer trelis_root")
	if rec.Code != http.StatusBadGateway {
		t.Fatalf("POST /mcp-servers/test = %d %s, want 502", rec.Code, rec.Body)
	}
	if e := decode(t, rec).Error; e == nil || !strings.Contains(e.Message, "unauthorized") {
		t.Errorf("error = %+v, want the classified cause", e)
	}
	if len(manager.tested) != 1 || manager.tested[0].HeaderName != "X-API-Key" ||
		manager.tested[0].HeaderValue != "wrong" {
		t.Errorf("tested = %+v, want the probe to carry the header", manager.tested)
	}
}

func TestTheMCPOAuthCallbackIsPublicAndGeneric(t *testing.T) {
	repo := newStubMCPServers()
	manager := newStubMCPManager()
	h := newMCPServerRouter(mcpService(t, repo, manager))
	const marker = "callback-state-marker-6d2f"

	rec := doJSON(t, h, http.MethodGet, "/oauth/mcp/callback?state="+marker+"&code=x", "", "")
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("GET /oauth/mcp/callback without a key = %d %s, want the generic 400", rec.Code, rec.Body)
	}
	if got := rec.Header().Get("Content-Type"); got != "text/html; charset=utf-8" {
		t.Errorf("Content-Type = %q, want text/html", got)
	}
	if got := rec.Header().Get("Cache-Control"); got != "no-store" {
		t.Errorf("Cache-Control = %q, want no-store", got)
	}
	if got := rec.Header().Get("Referrer-Policy"); got != "no-referrer" {
		t.Errorf("Referrer-Policy = %q, want no-referrer", got)
	}
	if strings.Contains(rec.Body.String(), marker) || strings.Contains(rec.Body.String(), "<details>") {
		t.Errorf("page = %s, want no state and no detail", rec.Body)
	}
	if !strings.Contains(rec.Body.String(), "The connection could not be completed.") {
		t.Errorf("page = %s, want the one generic failure text", rec.Body)
	}
}

func TestConnectAnswersTheFailureStates(t *testing.T) {
	repo := newStubMCPServers()
	manager := newStubMCPManager()
	repo.servers["header"] = types.MCPServerRecord{
		ID: uuid.New(), Name: "header", URL: "http://header/mcp", Tools: []string{"a"},
		AuthKind: types.MCPAuthHeader, HeaderName: "Authorization",
	}
	repo.servers["oauth"] = types.MCPServerRecord{
		ID: uuid.New(), Name: "oauth", URL: "http://oauth/mcp", Tools: []string{"a"},
		AuthKind: types.MCPAuthOAuth,
	}
	yaml := config.MCPServer{Name: "yaml", Transport: config.MCPTransportHTTP,
		URL: "http://yaml/mcp", Tools: []string{"a"}}
	h := mcpAuthRouter(t, repo, manager, yaml)

	for _, tc := range []struct {
		name string
		path string
		want int
	}{
		{"unknown", "/mcp-servers/missing/oauth/connect", http.StatusNotFound},
		{"config name", "/mcp-servers/yaml/oauth/connect", http.StatusConflict},
		{"not oauth", "/mcp-servers/header/oauth/connect", http.StatusConflict},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := doJSON(t, h, http.MethodPost, tc.path, "", "Bearer trelis_root")
			if rec.Code != tc.want {
				t.Errorf("POST %s = %d %s, want %d", tc.path, rec.Code, rec.Body, tc.want)
			}
		})
	}
}
