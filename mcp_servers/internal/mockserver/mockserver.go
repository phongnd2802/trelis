// Package mockserver holds what the mock MCP servers under mcp_servers/
// share: a stderr logger, an HTTP server that stops on SIGINT or SIGTERM, and
// small helpers for tool results.
//
// The mock servers exist to exercise Trelis's MCP client by hand and in demos
// (stdio and streamable HTTP transports, the tool allow-list, static header
// and OAuth authentication, Tool Approval, untrusted results, timeouts). They
// hold made-up data in memory and never reach a real service.
package mockserver

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"go.uber.org/zap"
)

// NewLogger returns a logger that writes to stderr. A stdio MCP server owns
// stdout for JSON-RPC, so nothing a mock server logs may go there.
func NewLogger(name string) *zap.Logger {
	cfg := zap.NewDevelopmentConfig()
	cfg.OutputPaths = []string{"stderr"}
	cfg.ErrorOutputPaths = []string{"stderr"}
	cfg.DisableStacktrace = true
	log, err := cfg.Build()
	if err != nil {
		// The config above is static, so a build error is a programming error.
		panic(fmt.Sprintf("build the logger: %v", err))
	}
	return log.Named(name)
}

// SignalContext returns a context cancelled on SIGINT or SIGTERM.
func SignalContext() (context.Context, context.CancelFunc) {
	return signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
}

// ListenAndServe serves handler on addr until ctx is cancelled, then shuts
// down within five seconds.
func ListenAndServe(ctx context.Context, log *zap.Logger, addr string, handler http.Handler) error {
	srv := &http.Server{Addr: addr, Handler: handler, ReadHeaderTimeout: 10 * time.Second}
	errc := make(chan error, 1)
	go func() { errc <- srv.ListenAndServe() }()
	log.Info("listening", zap.String("addr", addr))
	select {
	case err := <-errc:
		return fmt.Errorf("listen on %s: %w", addr, err)
	case <-ctx.Done():
	}
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return fmt.Errorf("shut down: %w", err)
	}
	log.Info("stopped")
	return nil
}

// StreamableHandler serves one MCP server over streamable HTTP. Every request
// shares the same server, so in-memory state lives as long as the process.
func StreamableHandler(server *mcp.Server) http.Handler {
	return mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server }, nil)
}

// Text is a successful tool result holding one text block.
func Text(format string, args ...any) *mcp.CallToolResult {
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: fmt.Sprintf(format, args...)}}}
}

// ToolError is a tool result that reports a failure to the model, as opposed
// to a protocol error: the call happened and the tool says it failed.
func ToolError(format string, args ...any) *mcp.CallToolResult {
	result := Text(format, args...)
	result.IsError = true
	return result
}

// Env returns the environment variable key, or fallback when it is unset or
// empty.
func Env(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}
