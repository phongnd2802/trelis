// Command calendar is a mock calendar MCP server over streamable HTTP,
// protected by OAuth 2.1, with its own mock authorization server on the same
// origin.
//
// It shows the OAuth Connect flow of Trelis's MCP Servers page: Trelis finds
// the authorization server through the protected-resource metadata, registers
// itself with Dynamic Client Registration, sends the operator to a consent
// page, exchanges the code with PKCE and later refreshes the access token.
// Every client, code and token lives in memory, so a restart forgets them and
// Trelis has to reconnect.
//
// Environment:
//
//	MOCK_CALENDAR_ADDR        listen address (default 127.0.0.1:8093)
//	MOCK_CALENDAR_PUBLIC_URL  the origin browsers and Trelis use (default http://<addr>)
//	MOCK_CALENDAR_TOKEN_TTL   access token lifetime, a Go duration (default 1h)
//	MOCK_CALENDAR_CLIENT_ID   optional pre-registered client ID, for Trelis's client ID field
//	MOCK_CALENDAR_CLIENT_SECRET  its secret; empty makes it a public client
package main

import (
	"context"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"go.uber.org/zap"

	"github.com/phongnd2802/trelis/mcp_servers/internal/mockserver"
)

// event is one calendar entry.
type event struct {
	Date  string // YYYY-MM-DD
	Start string // HH:MM
	End   string // HH:MM
	Title string
}

// calendar is the in-memory event store.
type calendar struct {
	mu     sync.Mutex
	events []event
}

func newCalendar(today time.Time) *calendar {
	day := func(offset int) string { return today.AddDate(0, 0, offset).Format(time.DateOnly) }
	return &calendar{events: []event{
		{Date: day(0), Start: "09:00", End: "09:30", Title: "Daily stand-up"},
		{Date: day(0), Start: "14:00", End: "15:00", Title: "Review the Q4 tax finalisation checklist"},
		{Date: day(1), Start: "10:00", End: "11:00", Title: "Meet the auditors"},
		{Date: day(3), Start: "16:00", End: "16:30", Title: "Submit dependant registrations"},
	}}
}

type listEventsInput struct {
	Date string `json:"date,omitempty" jsonschema:"a day as YYYY-MM-DD; empty lists every event"`
}

type createEventInput struct {
	Title string `json:"title" jsonschema:"what the event is"`
	Date  string `json:"date" jsonschema:"the day as YYYY-MM-DD"`
	Start string `json:"start" jsonschema:"start time as HH:MM, 24-hour"`
	End   string `json:"end" jsonschema:"end time as HH:MM, 24-hour, after start"`
}

func main() {
	log := mockserver.NewLogger("calendar")
	defer func() { _ = log.Sync() }()
	ctx, stop := mockserver.SignalContext()
	defer stop()

	addr := mockserver.Env("MOCK_CALENDAR_ADDR", "127.0.0.1:8093")
	publicURL := strings.TrimRight(mockserver.Env("MOCK_CALENDAR_PUBLIC_URL", "http://"+addr), "/")
	ttl, err := time.ParseDuration(mockserver.Env("MOCK_CALENDAR_TOKEN_TTL", "1h"))
	if err != nil || ttl <= 0 {
		log.Error("MOCK_CALENDAR_TOKEN_TTL must be a positive Go duration, such as 1h or 90s")
		os.Exit(2)
	}

	as := newAuthServer(log, publicURL, ttl, time.Now)
	if id := os.Getenv("MOCK_CALENDAR_CLIENT_ID"); id != "" {
		as.preRegister(id, os.Getenv("MOCK_CALENDAR_CLIENT_SECRET"))
		log.Info("pre-registered a client", zap.String("client_id", id))
	}
	handler := as.routes(mockserver.StreamableHandler(newServer(log, newCalendar(time.Now()))))
	if err := mockserver.ListenAndServe(ctx, log, addr, handler); err != nil {
		log.Error("serve", zap.Error(err))
		os.Exit(1)
	}
}

// newServer builds the calendar MCP server over cal.
func newServer(log *zap.Logger, cal *calendar) *mcp.Server {
	server := mcp.NewServer(&mcp.Implementation{Name: "mock-calendar", Version: "1.0.0"}, nil)

	mcp.AddTool(server, &mcp.Tool{
		Name:        "list_events",
		Description: "List calendar events, for one day or all of them, sorted by date and start time.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
	}, func(_ context.Context, _ *mcp.CallToolRequest, in listEventsInput) (*mcp.CallToolResult, any, error) {
		if in.Date != "" {
			if _, err := time.Parse(time.DateOnly, in.Date); err != nil {
				return mockserver.ToolError("date %q is not YYYY-MM-DD", in.Date), nil, nil
			}
		}
		cal.mu.Lock()
		events := slices.Clone(cal.events)
		cal.mu.Unlock()
		slices.SortFunc(events, func(a, b event) int {
			return strings.Compare(a.Date+a.Start, b.Date+b.Start)
		})
		var lines []string
		for _, e := range events {
			if in.Date == "" || e.Date == in.Date {
				lines = append(lines, fmt.Sprintf("%s %s–%s  %s", e.Date, e.Start, e.End, e.Title))
			}
		}
		log.Info("list_events", zap.Int("events", len(lines)))
		if len(lines) == 0 {
			return mockserver.Text("No events."), nil, nil
		}
		return mockserver.Text("%s", strings.Join(lines, "\n")), nil, nil
	})

	mcp.AddTool(server, &mcp.Tool{
		Name:        "create_event",
		Description: "Add an event to the calendar.",
	}, func(_ context.Context, _ *mcp.CallToolRequest, in createEventInput) (*mcp.CallToolResult, any, error) {
		if strings.TrimSpace(in.Title) == "" {
			return mockserver.ToolError("title must not be empty"), nil, nil
		}
		if _, err := time.Parse(time.DateOnly, in.Date); err != nil {
			return mockserver.ToolError("date %q is not YYYY-MM-DD", in.Date), nil, nil
		}
		start, errStart := time.Parse("15:04", in.Start)
		end, errEnd := time.Parse("15:04", in.End)
		if errStart != nil || errEnd != nil || !end.After(start) {
			return mockserver.ToolError("start and end must be HH:MM with end after start"), nil, nil
		}
		cal.mu.Lock()
		cal.events = append(cal.events, event{Date: in.Date, Start: in.Start, End: in.End, Title: in.Title})
		n := len(cal.events)
		cal.mu.Unlock()
		log.Info("create_event", zap.Int("events", n))
		return mockserver.Text("Created %q on %s %s–%s.", in.Title, in.Date, in.Start, in.End), nil, nil
	})

	return server
}
