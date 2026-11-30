package mcpclient

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"

	"github.com/phongnd2802/trelis/internal/config"
	"github.com/phongnd2802/trelis/internal/logger"
	"github.com/phongnd2802/trelis/internal/types"
	"github.com/phongnd2802/trelis/internal/types/interfaces"
)

// addEchoTool adds one tool that returns its own name as text, so a call
// proves its session is still open.
func addEchoTool(server *mcp.Server, name string) {
	server.AddTool(&mcp.Tool{Name: name, Description: "the " + name + " tool", InputSchema: testSchema()},
		func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: name}}}, nil
		})
}

// inMemoryDialer returns a dial function that gives every Apply a fresh
// in-memory connection to server.
func inMemoryDialer(t *testing.T, server *mcp.Server) func(context.Context, config.MCPServer) (*Session, error) {
	t.Helper()
	return func(ctx context.Context, cfg config.MCPServer) (*Session, error) {
		serverTransport, clientTransport := mcp.NewInMemoryTransports()
		serverSession, err := server.Connect(ctx, serverTransport, nil)
		if err != nil {
			return nil, err
		}
		t.Cleanup(func() { _ = serverSession.Close() })
		return connect(ctx, cfg, clientTransport)
	}
}

// httpServerConfig is one http server entry for the manager tests.
func httpServerConfig(name string, tools ...string) config.MCPServer {
	return config.MCPServer{Name: name, Transport: config.MCPTransportHTTP, Tools: tools}
}

// callTool calls the named tool of a snapshot and returns its error.
func callTool(t *testing.T, tools []interfaces.AgentTool, name string) error {
	t.Helper()
	for _, tool := range tools {
		if tool.Name() != name {
			continue
		}
		_, err := tool.Call(context.Background(), types.AgentToolCall{Arguments: []byte(`{}`)})
		return err
	}
	t.Fatalf("no tool %q in the snapshot", name)
	return nil
}

func TestManagerApplyThenSnapshotReturnsTheAllowListedTools(t *testing.T) {
	server := newTestServer(t)
	addEchoTool(server, "fetch")
	m := newManager(inMemoryDialer(t, server))
	t.Cleanup(m.Close)

	status := m.Apply(context.Background(), httpServerConfig("web", "fetch"))
	if !status.Connected || status.Failure != nil || len(status.MissingTools) != 0 {
		t.Fatalf("Apply = %+v, want connected with no missing tool", status)
	}

	tools, release := m.Snapshot()
	defer release()
	if len(tools) != 1 || tools[0].Name() != "web__fetch" {
		t.Fatalf("snapshot = %+v, want web__fetch", tools)
	}
	if err := callTool(t, tools, "web__fetch"); err != nil {
		t.Errorf("call = %v, want the connected tool to run", err)
	}
}

func TestManagerReapplySwapsTheToolsAndKeepsTheOldSessionUntilReleased(t *testing.T) {
	server := newTestServer(t)
	addEchoTool(server, "fetch")
	addEchoTool(server, "search")
	m := newManager(inMemoryDialer(t, server))
	t.Cleanup(m.Close)

	m.Apply(context.Background(), httpServerConfig("web", "fetch"))
	oldTools, releaseOld := m.Snapshot()
	if len(oldTools) != 1 || oldTools[0].Name() != "web__fetch" {
		t.Fatalf("first snapshot = %+v, want web__fetch", oldTools)
	}

	status := m.Apply(context.Background(), httpServerConfig("web", "search"))
	if !status.Connected {
		t.Fatalf("second Apply = %+v, want connected", status)
	}
	newTools, releaseNew := m.Snapshot()
	defer releaseNew()
	if len(newTools) != 1 || newTools[0].Name() != "web__search" {
		t.Fatalf("second snapshot = %+v, want only web__search", newTools)
	}

	// The running answer still calls the tool its snapshot took.
	if err := callTool(t, oldTools, "web__fetch"); err != nil {
		t.Errorf("the old snapshot's call = %v, want its session kept open", err)
	}
	releaseOld()

	var toolErr *types.AgentToolError
	if err := callTool(t, oldTools, "web__fetch"); !errors.As(err, &toolErr) {
		t.Errorf("the released snapshot's call = %v, want the closed session's tool error", err)
	}
	if err := callTool(t, newTools, "web__search"); err != nil {
		t.Errorf("the new snapshot's call = %v, want it unaffected by the old close", err)
	}
}

func TestManagerRemoveDropsTheServerAndKeepsAHeldSessionOpen(t *testing.T) {
	server := newTestServer(t)
	addEchoTool(server, "fetch")
	m := newManager(inMemoryDialer(t, server))
	t.Cleanup(m.Close)

	m.Apply(context.Background(), httpServerConfig("web", "fetch"))
	tools, release := m.Snapshot()

	m.Remove(context.Background(), "web")
	if _, ok := m.Statuses()["web"]; ok {
		t.Error("Statuses after Remove = present, want the server gone")
	}
	if next, nextRelease := m.Snapshot(); len(next) != 0 {
		t.Errorf("snapshot after Remove = %+v, want no tools", next)
	} else {
		nextRelease()
	}
	if err := callTool(t, tools, "web__fetch"); err != nil {
		t.Errorf("the held snapshot's call = %v, want its session kept open", err)
	}

	release()
	var toolErr *types.AgentToolError
	if err := callTool(t, tools, "web__fetch"); !errors.As(err, &toolErr) {
		t.Errorf("the released snapshot's call = %v, want the closed session's tool error", err)
	}
}

func TestManagerAFailedDialReplacesTheEntryAndLogsOnlyTheCause(t *testing.T) {
	const marker = "server-controlled-marker-7b2e"
	m := newManager(func(context.Context, config.MCPServer) (*Session, error) {
		return nil, &jsonrpc.Error{Code: jsonrpc.CodeInternalError, Message: marker}
	})
	t.Cleanup(m.Close)

	core, logs := observer.New(zapcore.WarnLevel)
	ctx := logger.WithContext(context.Background(), zap.New(core))
	status := m.Apply(ctx, httpServerConfig("docs", "search"))
	if status.Connected || status.Failure == nil ||
		status.Failure.Cause != CauseServerError || status.Failure.Code != int64(jsonrpc.CodeInternalError) {
		t.Fatalf("Apply = %+v, want failed with server_error and its code", status)
	}
	tools, release := m.Snapshot()
	release()
	if len(tools) != 0 {
		t.Errorf("snapshot = %+v, want no tool from a failed server", tools)
	}

	entries := logs.FilterMessage("mcp: server skipped").All()
	if len(entries) != 1 {
		t.Fatalf("skip logs = %d, want one: %v", len(entries), logs.All())
	}
	fields := entries[0].ContextMap()
	if fields["server"] != "docs" || fields["cause"] != CauseServerError ||
		fields["code"] != int64(jsonrpc.CodeInternalError) {
		t.Errorf("log fields = %v, want the server, cause and code", fields)
	}
	for key, value := range fields {
		if strings.Contains(key, marker) || strings.Contains(fmt.Sprint(value), marker) {
			t.Errorf("log field %q = %v carries the server's message", key, value)
		}
	}
	if strings.Contains(entries[0].Message, marker) {
		t.Errorf("log message %q carries the server's message", entries[0].Message)
	}
}

func TestManagerLogsAConfiguredToolTheServerDoesNotOffer(t *testing.T) {
	server := newTestServer(t)
	addEchoTool(server, "fetch")
	m := newManager(inMemoryDialer(t, server))
	t.Cleanup(m.Close)
	core, logs := observer.New(zapcore.WarnLevel)
	ctx := logger.WithContext(context.Background(), zap.New(core))

	status := m.Apply(ctx, httpServerConfig("web", "fetch", "missing"))
	if !status.Connected || len(status.MissingTools) != 1 || status.MissingTools[0] != "missing" {
		t.Fatalf("Apply = %+v, want connected with missing [missing]", status)
	}
	entries := logs.FilterMessage("mcp: configured tool not offered").All()
	if len(entries) != 1 || entries[0].ContextMap()["server"] != "web" ||
		entries[0].ContextMap()["tool"] != "missing" {
		t.Errorf("missing-tool logs = %v, want web/missing", entries)
	}
}

func TestManagerStatusCarriesTheOfferedToolsOfAConnectedServer(t *testing.T) {
	server := newTestServer(t)
	addEchoTool(server, "search")
	addEchoTool(server, "fetch")
	m := newManager(inMemoryDialer(t, server))
	t.Cleanup(m.Close)
	ctx := context.Background()

	m.Apply(ctx, httpServerConfig("web", "search"))
	status := m.Statuses()["web"]
	want := []types.MCPToolInfo{
		{Name: "fetch", Description: "the fetch tool"},
		{Name: "search", Description: "the search tool"},
	}
	if !status.Connected || !slices.Equal(status.OfferedTools, want) {
		t.Fatalf("Statuses[web] = %+v, want the sorted offered tools", status)
	}

	m.Fail(ctx, "web", types.MCPFailureTransport, nil)
	if offered := m.Statuses()["web"].OfferedTools; len(offered) != 0 {
		t.Errorf("offered tools after Fail = %+v, want none", offered)
	}
}

func TestManagerReleaseTwiceIsHarmless(t *testing.T) {
	server := newTestServer(t)
	addEchoTool(server, "fetch")
	m := newManager(inMemoryDialer(t, server))
	t.Cleanup(m.Close)

	m.Apply(context.Background(), httpServerConfig("web", "fetch"))
	first, releaseFirst := m.Snapshot()
	second, releaseSecond := m.Snapshot()
	m.Remove(context.Background(), "web")
	releaseFirst()
	releaseFirst()

	// The double release must not drop the second snapshot's reference and
	// close the session under it.
	if err := callTool(t, second, "web__fetch"); err != nil {
		t.Errorf("the second snapshot's call after a double release = %v, want its session open", err)
	}
	releaseSecond()
	var toolErr *types.AgentToolError
	if err := callTool(t, first, "web__fetch"); !errors.As(err, &toolErr) {
		t.Errorf("a call after the last release = %v, want the closed session's error", err)
	}

	m.Apply(context.Background(), httpServerConfig("web", "fetch"))
	if next, nextRelease := m.Snapshot(); len(next) != 1 {
		t.Errorf("snapshot after a double release = %+v, want the reapplied tool", next)
	} else {
		nextRelease()
	}
}

func TestManagerCloseThenReleaseClosesASessionOnce(t *testing.T) {
	server := newTestServer(t)
	addEchoTool(server, "fetch")
	m := newManager(inMemoryDialer(t, server))
	closes := 0
	realEnd := m.endSession
	m.endSession = func(ctx context.Context, session *Session) {
		closes++
		realEnd(ctx, session)
	}

	m.Apply(context.Background(), httpServerConfig("web", "fetch"))
	_, release := m.Snapshot()
	m.Close()
	if closes != 1 {
		t.Fatalf("closes after Close = %d, want 1", closes)
	}
	release()
	if closes != 1 {
		t.Errorf("closes after the late release = %d, want the already-closed session left alone", closes)
	}
}

func TestManagerCloseClosesEverySessionAndEmptiesTheSnapshot(t *testing.T) {
	server := newTestServer(t)
	addEchoTool(server, "fetch")
	m := newManager(inMemoryDialer(t, server))

	m.Apply(context.Background(), httpServerConfig("web", "fetch"))
	tools, release := m.Snapshot()
	m.Close()

	var toolErr *types.AgentToolError
	if err := callTool(t, tools, "web__fetch"); !errors.As(err, &toolErr) {
		t.Errorf("a call after Close = %v, want the closed session's tool error", err)
	}
	if next, nextRelease := m.Snapshot(); len(next) != 0 {
		t.Errorf("snapshot after Close = %+v, want no tools", next)
	} else {
		nextRelease()
	}
	if _, ok := m.Statuses()["web"]; ok {
		t.Error("Statuses after Close = present, want the server gone")
	}
	release()
}

func TestManagerTestReturnsEveryOfferedToolAndClassifiesAFailure(t *testing.T) {
	server := newTestServer(t)
	addEchoTool(server, "zeta")
	addEchoTool(server, "alpha")
	m := newManager(inMemoryDialer(t, server))
	t.Cleanup(m.Close)

	tools, failure := m.Test(context.Background(), httpServerConfig("probe"))
	if failure != nil {
		t.Fatalf("Test failure = %+v, want none", failure)
	}
	if len(tools) != 2 || tools[0].Name != "alpha" || tools[1].Name != "zeta" {
		t.Errorf("Test tools = %+v, want every tool by name", tools)
	}
	if tools[0].Description != "the alpha tool" {
		t.Errorf("description = %q, want the server's", tools[0].Description)
	}

	const marker = "unreachable-marker"
	failing := newManager(func(context.Context, config.MCPServer) (*Session, error) {
		return nil, &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: marker}
	})
	t.Cleanup(failing.Close)
	none, failure := failing.Test(context.Background(), httpServerConfig("probe"))
	if len(none) != 0 || failure == nil || failure.Cause != CauseServerError ||
		failure.Code != int64(jsonrpc.CodeInvalidParams) {
		t.Errorf("Test on a failed dial = %+v, %+v; want the classified server error", none, failure)
	}
	if strings.Contains(fmt.Sprintf("%+v", failure), marker) {
		t.Errorf("failure %+v carries the server's message", failure)
	}
}
