package service

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"go.uber.org/zap"

	"github.com/phongnd2802/trelis/internal/application/repository"
	"github.com/phongnd2802/trelis/internal/config"
	apperrors "github.com/phongnd2802/trelis/internal/errors"
	"github.com/phongnd2802/trelis/internal/logger"
	"github.com/phongnd2802/trelis/internal/types"
	"github.com/phongnd2802/trelis/internal/types/interfaces"
)

// mcpServerService manages the HTTP MCP servers stored in Postgres beside the
// YAML allow-list. Every write stores the row before it applies the server to
// the running tool set, so a failed connection still leaves the operator's
// definition saved (ADR-0012).
type mcpServerService struct {
	repo    interfaces.MCPServerRepository
	manager interfaces.MCPServerManager
	// configured is mcp.servers from the YAML file: listed read-only and
	// never stored or changed through the API.
	configured []config.MCPServer
	// mu serializes saves and deletes, so two requests cannot interleave a
	// name check with its apply. One Trelis process manages its servers
	// (ADR-0010, ADR-0012).
	mu sync.Mutex
}

// NewMCPServerService returns the operator's MCP server use cases. configured
// is mcp.servers from the YAML file, in config order.
func NewMCPServerService(repo interfaces.MCPServerRepository,
	manager interfaces.MCPServerManager, configured []config.MCPServer,
) interfaces.MCPServerService {
	return &mcpServerService{
		repo:       repo,
		manager:    manager,
		configured: slices.Clone(configured),
	}
}

// ListMCPServers returns every YAML server in config order, then every stored
// server by name. A stored name that a YAML entry now also uses is listed as
// a conflict. The manager's statuses are read once, so the list describes one
// moment.
func (s *mcpServerService) ListMCPServers(ctx context.Context) ([]types.MCPServer, error) {
	if _, err := mcpOperator(ctx); err != nil {
		return nil, err
	}
	stored, err := s.repo.ListMCPServers(ctx)
	if err != nil {
		return nil, err
	}
	statuses := s.manager.Statuses()
	servers := make([]types.MCPServer, 0, len(s.configured)+len(stored))
	for _, server := range s.configured {
		servers = append(servers, configuredMCPServer(server, mcpStatus(statuses, server.Name)))
	}
	for _, record := range stored {
		if s.configuredName(record.Name) {
			servers = append(servers, conflictMCPServer(record))
			continue
		}
		servers = append(servers, storedMCPServer(record, mcpStatus(statuses, record.Name)))
	}
	return servers, nil
}

// CreateMCPServer validates and stores a new HTTP server, then applies it to
// the running tool set.
func (s *mcpServerService) CreateMCPServer(ctx context.Context,
	req types.MCPServerCreate,
) (*types.MCPServer, error) {
	op, err := mcpOperator(ctx)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.configuredName(req.Name) {
		return nil, errMCPConfiguredConflict(req.Name)
	}
	server, err := mcpServerConfig(req.Name, req.URL, req.Tools, req.Timeout)
	if err != nil {
		return nil, err
	}
	record, err := s.repo.CreateMCPServer(ctx, &types.MCPServerRecord{
		Name: server.Name, URL: server.URL, Timeout: server.Timeout, Tools: server.Tools,
	})
	if errors.Is(err, repository.ErrMCPServerExists) {
		return nil, apperrors.NewConflictError(fmt.Sprintf("MCP server %q already exists", req.Name))
	}
	if err != nil {
		return nil, err
	}
	// A client disconnecting mid-dial must not cancel the connection: the row
	// is committed and the next answer should see it. The server's own timeout
	// still bounds the dial.
	status := s.manager.Apply(context.WithoutCancel(ctx), server)
	logger.Ctx(ctx).Info("mcp: server created",
		zap.String("server", record.Name), zap.Stringer("principal", op.ID))
	item := storedMCPServer(*record, &status)
	return &item, nil
}

// UpdateMCPServer replaces the endpoint, timeout and allow-list of one stored
// server, then applies it. The name comes from the path and cannot change.
func (s *mcpServerService) UpdateMCPServer(ctx context.Context, name string,
	req types.MCPServerUpdate,
) (*types.MCPServer, error) {
	op, err := mcpOperator(ctx)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.configuredName(name) {
		return nil, errMCPConfiguredConflict(name)
	}
	server, err := mcpServerConfig(name, req.URL, req.Tools, req.Timeout)
	if err != nil {
		return nil, err
	}
	record, err := s.repo.UpdateMCPServer(ctx, &types.MCPServerRecord{
		Name: server.Name, URL: server.URL, Timeout: server.Timeout, Tools: server.Tools,
	})
	if errors.Is(err, repository.ErrMCPServerNotFound) {
		return nil, errMCPServerNotFound(name)
	}
	if err != nil {
		return nil, err
	}
	// The row is committed; a client disconnect must not cancel its dial. The
	// server's own timeout still bounds it.
	status := s.manager.Apply(context.WithoutCancel(ctx), server)
	logger.Ctx(ctx).Info("mcp: server updated",
		zap.String("server", record.Name), zap.Stringer("principal", op.ID))
	item := storedMCPServer(*record, &status)
	return &item, nil
}

// DeleteMCPServer removes one stored server and drops its session. A YAML name
// with no stored row is read-only and answers a conflict; a stored row that a
// YAML entry now shadows is still deletable, and deleting it leaves the YAML
// server's session untouched.
func (s *mcpServerService) DeleteMCPServer(ctx context.Context, name string) error {
	op, err := mcpOperator(ctx)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	configured := s.configuredName(name)
	if err := s.repo.DeleteMCPServer(ctx, name); errors.Is(err, repository.ErrMCPServerNotFound) {
		if configured {
			return errMCPConfiguredDelete(name)
		}
		return errMCPServerNotFound(name)
	} else if err != nil {
		return err
	}
	if !configured {
		s.manager.Remove(ctx, name)
	}
	logger.Ctx(ctx).Info("mcp: server deleted",
		zap.String("server", name), zap.Stringer("principal", op.ID))
	return nil
}

// LoadStoredMCPServers applies every stored server after the YAML entries.
// A stored name the YAML block also uses is skipped with a warning; the list
// reports it as conflict. It runs at startup, before the routes serve.
func (s *mcpServerService) LoadStoredMCPServers(ctx context.Context) error {
	stored, err := s.repo.ListMCPServers(ctx)
	if err != nil {
		return err
	}
	for _, record := range stored {
		if s.configuredName(record.Name) {
			logger.Ctx(ctx).Warn("mcp: stored server conflicts with config",
				zap.String("server", record.Name))
			continue
		}
		s.manager.Apply(ctx, mcpConfigServer(record))
	}
	return nil
}

// TestMCPServer dials an endpoint and returns every tool it offers, storing
// nothing. A failed dial is a bad gateway error naming the classified cause,
// never the server's text.
func (s *mcpServerService) TestMCPServer(ctx context.Context,
	req types.MCPServerTestRequest,
) (*types.MCPServerTestResult, error) {
	if _, err := mcpOperator(ctx); err != nil {
		return nil, err
	}
	timeout, err := mcpTimeout(req.Timeout)
	if err != nil {
		return nil, err
	}
	if errs := config.ValidateMCPHTTPConnect(req.URL, timeout); len(errs) > 0 {
		return nil, mcpValidationError(errs)
	}
	tools, failure := s.manager.Test(ctx, config.MCPServer{
		Name: "test", Transport: config.MCPTransportHTTP, URL: req.URL, Timeout: timeout,
	})
	if failure != nil {
		message := "could not connect to the MCP server: " + failure.Cause
		if failure.Cause == types.MCPFailureServerError {
			message += fmt.Sprintf(" (code %d)", failure.Code)
		}
		return nil, apperrors.NewBadGatewayError(message)
	}
	if tools == nil {
		tools = []types.MCPToolInfo{}
	}
	return &types.MCPServerTestResult{Tools: tools}, nil
}

// mcpOperator returns the caller when it is an operator. The check runs before
// any name is looked up, so a non-operator learns nothing; the router's
// middleware hides the routes entirely, and this keeps the service closed if
// it is ever wired without that middleware.
func mcpOperator(ctx context.Context) (types.Principal, error) {
	p, err := caller(ctx)
	if err != nil {
		return types.Principal{}, err
	}
	if !p.Operator {
		return types.Principal{}, apperrors.NewForbiddenError("Only an operator can manage MCP servers")
	}
	return p, nil
}

// configuredName reports whether the YAML block defines a server with name.
func (s *mcpServerService) configuredName(name string) bool {
	for _, server := range s.configured {
		if server.Name == name {
			return true
		}
	}
	return false
}

// mcpConfigServer turns one stored row into the config entry the manager
// dials. Every stored server is http; Timeout nil keeps the default.
func mcpConfigServer(record types.MCPServerRecord) config.MCPServer {
	return config.MCPServer{
		Name:      record.Name,
		Transport: config.MCPTransportHTTP,
		URL:       record.URL,
		Tools:     record.Tools,
		Timeout:   record.Timeout,
	}
}

// mcpServerConfig parses the timeout and validates one http server with the
// same rules the YAML block uses.
func mcpServerConfig(name, url string, tools []string, timeoutValue *string) (config.MCPServer, error) {
	timeout, err := mcpTimeout(timeoutValue)
	if err != nil {
		return config.MCPServer{}, err
	}
	server := config.MCPServer{
		Name: name, Transport: config.MCPTransportHTTP, URL: url, Tools: tools, Timeout: timeout,
	}
	if errs := config.ValidateMCPServer(server, fmt.Sprintf("mcp server %q", name)); len(errs) > 0 {
		return config.MCPServer{}, mcpValidationError(errs)
	}
	return server, nil
}

// mcpTimeout parses a request's optional duration. Nil keeps the default.
func mcpTimeout(value *string) (*time.Duration, error) {
	if value == nil {
		return nil, nil
	}
	timeout, err := time.ParseDuration(*value)
	if err != nil {
		return nil, apperrors.NewValidationError(
			fmt.Sprintf("timeout %q must be a Go duration such as \"5s\"", *value))
	}
	return &timeout, nil
}

// mcpValidationError turns the shared config rules' messages into one 400.
func mcpValidationError(errs []error) error {
	messages := make([]string, len(errs))
	for i, err := range errs {
		messages[i] = err.Error()
	}
	return apperrors.NewValidationError(strings.Join(messages, "; "))
}

// errMCPConfiguredConflict is what create and update answer for a name the
// YAML block defines: those entries are read-only through the API.
func errMCPConfiguredConflict(name string) error {
	return apperrors.NewConflictError(fmt.Sprintf(
		"MCP server %q is defined in config and cannot be changed through the API", name))
}

// errMCPConfiguredDelete is what delete answers for a YAML name that has no
// stored row: there is nothing stored to remove.
func errMCPConfiguredDelete(name string) error {
	return apperrors.NewConflictError(fmt.Sprintf(
		"MCP server %q is defined in config and has no stored row to delete", name))
}

// errMCPServerNotFound is what update and delete answer for a name no stored
// server has.
func errMCPServerNotFound(name string) error {
	return apperrors.NewNotFoundError(fmt.Sprintf("MCP server %q not found", name))
}

// configuredMCPServer renders one YAML entry. A stdio entry carries no URL,
// and neither transport exposes a command or its arguments.
func configuredMCPServer(server config.MCPServer, status *types.MCPConnectionStatus) types.MCPServer {
	item := types.MCPServer{
		Name:         server.Name,
		Source:       types.MCPServerSourceConfig,
		Transport:    server.Transport,
		Timeout:      server.TimeoutOrDefault().String(),
		Tools:        nonNilTools(server.Tools),
		Status:       types.MCPStateFailed,
		MissingTools: []string{},
	}
	if server.Transport == config.MCPTransportHTTP {
		item.URL = server.URL
	}
	applyMCPStatus(&item, status)
	return item
}

// storedMCPServer renders one stored row. A nil status means this process has
// not connected it, which reads as failed with no error.
func storedMCPServer(record types.MCPServerRecord, status *types.MCPConnectionStatus) types.MCPServer {
	item := storedMCPServerItem(record)
	applyMCPStatus(&item, status)
	return item
}

// conflictMCPServer renders a stored row whose name the YAML block also uses,
// so it is skipped and reported as a conflict.
func conflictMCPServer(record types.MCPServerRecord) types.MCPServer {
	item := storedMCPServerItem(record)
	item.Status = types.MCPStateConflict
	return item
}

// storedMCPServerItem renders the fields a stored row always carries.
func storedMCPServerItem(record types.MCPServerRecord) types.MCPServer {
	return types.MCPServer{
		Name:         record.Name,
		Source:       types.MCPServerSourceAPI,
		Transport:    config.MCPTransportHTTP,
		URL:          record.URL,
		Timeout:      config.MCPServer{Timeout: record.Timeout}.TimeoutOrDefault().String(),
		Tools:        nonNilTools(record.Tools),
		Status:       types.MCPStateFailed,
		MissingTools: []string{},
	}
}

// applyMCPStatus copies a manager status onto a list item. A nil status leaves
// the item failed with no error: this process has not connected the server.
func applyMCPStatus(item *types.MCPServer, status *types.MCPConnectionStatus) {
	if status == nil {
		return
	}
	if status.Connected {
		item.Status = types.MCPStateConnected
	}
	item.MissingTools = nonNilTools(status.MissingTools)
	item.LastError = status.Failure
}

// mcpStatus returns the manager status for name, or nil when it does not know
// the server.
func mcpStatus(statuses map[string]types.MCPConnectionStatus, name string) *types.MCPConnectionStatus {
	status, ok := statuses[name]
	if !ok {
		return nil
	}
	return &status
}

// nonNilTools returns a copy of tools, as an empty list when it is nil, so a
// list item always renders [] rather than null.
func nonNilTools(tools []string) []string {
	if tools == nil {
		return []string{}
	}
	return slices.Clone(tools)
}
