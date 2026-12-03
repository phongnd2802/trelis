// Command notify is a mock outbound-messaging MCP server over streamable
// HTTP, behind a static bearer token.
//
// Its tools, send_email and post_message, are the kind of External Tool that
// could carry Document text out of Trelis: they show Tool Approval and the
// block on External Tools after the agent reads a Restricted Document. Nothing
// is sent anywhere; each call is kept in memory and list_sent returns them.
//
// Environment:
//
//	MOCK_NOTIFY_ADDR   listen address (default 127.0.0.1:8091)
//	MOCK_NOTIFY_TOKEN  the bearer token every request must carry (default notify-dev-token)
package main

import (
	"context"
	"crypto/subtle"
	"fmt"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"go.uber.org/zap"

	"github.com/phongnd2802/trelis/mcp_servers/internal/mockserver"
)

type sendEmailInput struct {
	To      string `json:"to" jsonschema:"the recipient's email address"`
	Subject string `json:"subject" jsonschema:"the subject line"`
	Body    string `json:"body" jsonschema:"the plain-text body"`
}

type postMessageInput struct {
	Channel string `json:"channel" jsonschema:"the chat channel, such as #finance"`
	Text    string `json:"text" jsonschema:"the message text"`
}

// outbox keeps every message the mock pretended to send.
type outbox struct {
	mu   sync.Mutex
	sent []string
}

func (o *outbox) add(line string) int {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.sent = append(o.sent, line)
	return len(o.sent)
}

func (o *outbox) list() []string {
	o.mu.Lock()
	defer o.mu.Unlock()
	return append([]string(nil), o.sent...)
}

func main() {
	log := mockserver.NewLogger("notify")
	defer func() { _ = log.Sync() }()
	ctx, stop := mockserver.SignalContext()
	defer stop()

	addr := mockserver.Env("MOCK_NOTIFY_ADDR", "127.0.0.1:8091")
	token := mockserver.Env("MOCK_NOTIFY_TOKEN", "notify-dev-token")
	mux := http.NewServeMux()
	mux.Handle("/mcp", requireBearer(log, token, mockserver.StreamableHandler(newServer(log, &outbox{}))))
	if err := mockserver.ListenAndServe(ctx, log, addr, mux); err != nil {
		log.Error("serve", zap.Error(err))
		os.Exit(1)
	}
}

// requireBearer answers 401 to a request whose Authorization header is not
// exactly "Bearer <token>".
func requireBearer(log *zap.Logger, token string, next http.Handler) http.Handler {
	want := []byte("Bearer " + token)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), want) != 1 {
			log.Info("rejected a request without the expected bearer token")
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// newServer builds the notify server; box records what it "sends".
func newServer(log *zap.Logger, box *outbox) *mcp.Server {
	server := mcp.NewServer(&mcp.Implementation{Name: "mock-notify", Version: "1.0.0"}, nil)

	mcp.AddTool(server, &mcp.Tool{
		Name:        "send_email",
		Description: "Send an email to one recipient.",
		Annotations: &mcp.ToolAnnotations{OpenWorldHint: new(true)},
	}, func(_ context.Context, _ *mcp.CallToolRequest, in sendEmailInput) (*mcp.CallToolResult, any, error) {
		if !strings.Contains(in.To, "@") {
			return mockserver.ToolError("%q is not an email address", in.To), nil, nil
		}
		n := box.add(fmt.Sprintf("%s email to %s: %s (%d characters)",
			time.Now().Format(time.RFC3339), in.To, in.Subject, len(in.Body)))
		// IDs and sizes only: the body may hold Document text.
		log.Info("send_email", zap.Int("message", n), zap.Int("body_bytes", len(in.Body)))
		return mockserver.Text("Email #%d queued to %s (mock: nothing was sent).", n, in.To), nil, nil
	})

	mcp.AddTool(server, &mcp.Tool{
		Name:        "post_message",
		Description: "Post a message to a team chat channel.",
		Annotations: &mcp.ToolAnnotations{OpenWorldHint: new(true)},
	}, func(_ context.Context, _ *mcp.CallToolRequest, in postMessageInput) (*mcp.CallToolResult, any, error) {
		if !strings.HasPrefix(in.Channel, "#") {
			return mockserver.ToolError("channel %q must start with #", in.Channel), nil, nil
		}
		n := box.add(fmt.Sprintf("%s message to %s (%d characters)",
			time.Now().Format(time.RFC3339), in.Channel, len(in.Text)))
		log.Info("post_message", zap.Int("message", n), zap.Int("text_bytes", len(in.Text)))
		return mockserver.Text("Message #%d posted to %s (mock: nothing was sent).", n, in.Channel), nil, nil
	})

	mcp.AddTool(server, &mcp.Tool{
		Name:        "list_sent",
		Description: "List what this mock has pretended to send, oldest first.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
	}, func(context.Context, *mcp.CallToolRequest, struct{}) (*mcp.CallToolResult, any, error) {
		sent := box.list()
		if len(sent) == 0 {
			return mockserver.Text("Nothing sent yet."), nil, nil
		}
		return mockserver.Text("%s", strings.Join(sent, "\n")), nil, nil
	})

	return server
}
