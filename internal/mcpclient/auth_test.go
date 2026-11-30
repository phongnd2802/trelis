package mcpclient

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/phongnd2802/trelis/internal/config"
	"github.com/phongnd2802/trelis/internal/types"
)

// startHeaderServer starts an in-process MCP server that answers 401 unless
// every request carries header: value.
func startHeaderServer(t *testing.T, header, value string) *httptest.Server {
	t.Helper()
	server := newTestServer(t)
	addEchoTool(server, "lookup")
	streamable := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server }, nil)
	httpServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get(header) != value {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		streamable.ServeHTTP(w, r)
	}))
	t.Cleanup(httpServer.Close)
	return httpServer
}

// headerServerConfig is one header-auth server entry for the tests.
func headerServerConfig(t *testing.T, url, value string) config.MCPServer {
	t.Helper()
	timeout := 5 * time.Second
	return config.MCPServer{
		Name:        "docs",
		Transport:   config.MCPTransportHTTP,
		URL:         url,
		Tools:       []string{"lookup"},
		Timeout:     &timeout,
		Auth:        types.MCPAuthHeader,
		HeaderName:  "Authorization",
		HeaderValue: value,
	}
}

func TestHeaderAuthSendsTheHeaderOnEveryRequest(t *testing.T) {
	const value = "Bearer static-secret-3f8a"
	httpServer := startHeaderServer(t, "Authorization", value)

	session, err := Dial(context.Background(), headerServerConfig(t, httpServer.URL+"/mcp", value))
	if err != nil {
		t.Fatalf("Dial with the header: %v", err)
	}
	t.Cleanup(func() { _ = session.Close() })

	if _, err := session.Tools()[0].Call(context.Background(), types.AgentToolCall{
		Arguments: []byte(`{}`),
	}); err != nil {
		t.Errorf("Call = %v, want the header on the tool request too", err)
	}
}

func TestARejectedStaticHeaderIsUnauthorized(t *testing.T) {
	httpServer := startHeaderServer(t, "Authorization", "Bearer the-right-one")

	_, err := Dial(context.Background(), headerServerConfig(t, httpServer.URL+"/mcp", "Bearer the-wrong-one"))
	if err == nil {
		t.Fatal("Dial with the wrong header = nil error, want a rejection")
	}
	if failure := Classify(err); failure.Cause != CauseUnauthorized {
		t.Errorf("Classify = %+v, want cause %q", failure, CauseUnauthorized)
	}
}

func TestNoAuthAgainstAProtectedServerIsUnauthorized(t *testing.T) {
	httpServer := startHeaderServer(t, "Authorization", "Bearer required")
	timeout := 5 * time.Second
	_, err := Dial(context.Background(), config.MCPServer{
		Name: "docs", Transport: config.MCPTransportHTTP, URL: httpServer.URL + "/mcp",
		Tools: []string{"lookup"}, Timeout: &timeout,
	})
	if err == nil {
		t.Fatal("Dial without authentication = nil error, want a rejection")
	}
	if failure := Classify(err); failure.Cause != CauseUnauthorized {
		t.Errorf("Classify = %+v, want cause %q", failure, CauseUnauthorized)
	}
}

func TestTransportRejectsAnOAuthServerWithoutAHandler(t *testing.T) {
	_, err := transport(context.Background(), config.MCPServer{
		Name: "docs", Transport: config.MCPTransportHTTP, URL: "http://docs/mcp",
		Auth: types.MCPAuthOAuth,
	})
	if err == nil {
		t.Fatal("transport with oauth and no handler = nil error, want a failure")
	}
}

func TestClassifyOAuthCauses(t *testing.T) {
	cases := []struct {
		name  string
		err   error
		cause string
	}{
		{"not connected", fmt.Errorf("wrapped: %w", ErrNotConnected), CauseNotConnected},
		{"needs reconnect", fmt.Errorf("wrapped: %w", ErrNeedsReconnect), CauseNeedsReconnect},
		{"unauthorized", fmt.Errorf("wrapped: %w", ErrUnauthorized), CauseUnauthorized},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := Classify(tc.err); got.Cause != tc.cause {
				t.Errorf("Classify = %+v, want cause %q", got, tc.cause)
			}
		})
	}
}
