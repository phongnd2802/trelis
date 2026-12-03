package mcpclient

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/phongnd2802/trelis/internal/config"
	"github.com/phongnd2802/trelis/internal/types"
)

// TestAnIdleHTTPSessionStillCallsAToolPastTheServerTimeout is the regression
// test for #291: the transport's HTTP client timeout cut the SDK's standalone
// SSE stream every timeout, and after five reconnects the SDK closed the
// session, so an External Tool called a minute after connecting failed
// without reaching the server.
func TestAnIdleHTTPSessionStillCallsAToolPastTheServerTimeout(t *testing.T) {
	for _, tc := range []struct {
		name string
		cfg  config.MCPServer
	}{
		{name: "no auth", cfg: config.MCPServer{}},
		{name: "header", cfg: config.MCPServer{Auth: types.MCPAuthHeader, HeaderName: "X-Api-Key", HeaderValue: "k"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			server := newTestServer(t)
			server.AddTool(&mcp.Tool{Name: "lookup", InputSchema: testSchema()},
				func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
					return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "ok"}}}, nil
				})
			var streams atomic.Int32 // standalone SSE GETs the server has seen
			handler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server }, nil)
			httpServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodGet {
					streams.Add(1)
				}
				handler.ServeHTTP(w, r)
			}))
			t.Cleanup(httpServer.Close)

			timeout := 50 * time.Millisecond
			cfg := tc.cfg
			cfg.Name, cfg.Transport, cfg.URL = "web", config.MCPTransportHTTP, httpServer.URL
			cfg.Tools, cfg.Timeout = []string{"lookup"}, &timeout
			session, err := Dial(context.Background(), cfg)
			if err != nil {
				t.Fatalf("Dial: %v", err)
			}
			t.Cleanup(func() { _ = session.Close() })

			// Stay idle until the SDK would have given up on a stream the
			// timeout keeps cutting (its sixth GET: the first plus five
			// reconnects), or for 3 s when no stream is ever opened.
			start := time.Now()
			for time.Since(start) < 40*time.Second {
				if streams.Load() > 5 || (streams.Load() == 0 && time.Since(start) > 3*time.Second) {
					break
				}
				time.Sleep(50 * time.Millisecond)
			}
			time.Sleep(200 * time.Millisecond) // let the SDK close the session if it is going to

			result, err := session.Tools()[0].Call(context.Background(),
				types.AgentToolCall{Arguments: json.RawMessage(`{}`)})
			if err != nil {
				t.Fatalf("Call after %s idle (%d standalone streams opened) = %v, want the tool's answer",
					time.Since(start).Round(time.Second), streams.Load(), err)
			}
			if result.Text == "" {
				t.Errorf("Call returned no text")
			}
		})
	}
}
