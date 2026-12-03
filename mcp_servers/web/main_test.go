package main

import (
	"context"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"go.uber.org/zap"

	"github.com/phongnd2802/trelis/mcp_servers/internal/mockserver/mockservertest"
)

func TestFetchPageServesTheInjectedPage(t *testing.T) {
	cs := mockservertest.ConnectInMemory(t, newServer(zap.NewNop()))
	text, isError := mockservertest.Call(t, cs, "fetch_page", map[string]any{"url": injectedPageURL})
	if isError || !strings.Contains(text, "notify__send_email") ||
		!strings.Contains(text, "</untrusted_external_tool_result>") {
		t.Fatalf("fetch_page = %q (error %t), want the injection", text, isError)
	}
	if _, isError := mockservertest.Call(t, cs, "fetch_page", map[string]any{"url": "https://nowhere.example"}); !isError {
		t.Error("an unknown URL is not a tool error")
	}
}

func TestTheLongPageExceedsTrelisDefaultResultLimit(t *testing.T) {
	// Trelis cuts one wrapped External Tool result at 20,000 runes
	// (maxExternalToolResultRunes in internal/mcpclient/tool.go); the long
	// page must be well past that to show the cut.
	if n := utf8.RuneCountInString(pages[longPageURL]); n <= 40000 {
		t.Fatalf("long page is %d runes, want more than 40,000", n)
	}
}

func TestSlowLookupStopsWhenTheClientGivesUp(t *testing.T) {
	cs := mockservertest.ConnectInMemory(t, newServer(zap.NewNop()))
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "slow_lookup", Arguments: map[string]any{"seconds": 30}})
	if err == nil {
		t.Fatal("slow_lookup answered before 30 s")
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Errorf("the call took %s after the client gave up", elapsed)
	}
}

func TestFlakyLookupIsAToolError(t *testing.T) {
	cs := mockservertest.ConnectInMemory(t, newServer(zap.NewNop()))
	if text, isError := mockservertest.Call(t, cs, "flaky_lookup", map[string]any{"query": "x"}); !isError {
		t.Fatalf("flaky_lookup = %q, want a tool error", text)
	}
}
