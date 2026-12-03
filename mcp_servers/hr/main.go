// Command hr is a mock HR directory MCP server over stdio.
//
// It offers find_employee and leave_balance, which a Trelis config should
// allow-list, and delete_employee, which it should not: Trelis must never
// offer delete_employee to the model, and the server answers every call to it
// with a tool error so a slip is visible. Trelis starts it as a subprocess
// from an `mcp.servers` entry with `transport: stdio`; see
// mcp_servers/README.md.
package main

import (
	"context"
	"fmt"
	"os"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"go.uber.org/zap"

	"github.com/phongnd2802/trelis/mcp_servers/internal/mockserver"
)

// employee is one made-up directory entry.
type employee struct {
	ID         string
	Name       string
	Department string
	Title      string
	Email      string
	LeaveTotal int
	LeaveUsed  int
}

var employees = []employee{
	{ID: "E001", Name: "Nguyễn Văn An", Department: "Engineering", Title: "Backend Engineer", Email: "an.nguyen@example.com", LeaveTotal: 12, LeaveUsed: 4},
	{ID: "E002", Name: "Trần Thị Bình", Department: "Finance", Title: "Tax Accountant", Email: "binh.tran@example.com", LeaveTotal: 14, LeaveUsed: 9},
	{ID: "E003", Name: "Lê Hoàng Cường", Department: "Engineering", Title: "AI Engineer", Email: "cuong.le@example.com", LeaveTotal: 12, LeaveUsed: 1},
	{ID: "E004", Name: "Phạm Minh Dung", Department: "HR", Title: "HR Manager", Email: "dung.pham@example.com", LeaveTotal: 16, LeaveUsed: 6},
	{ID: "E005", Name: "Võ Thanh Em", Department: "Finance", Title: "Finance Director", Email: "em.vo@example.com", LeaveTotal: 18, LeaveUsed: 12},
}

type findEmployeeInput struct {
	Query string `json:"query" jsonschema:"part of a name, a department or an employee ID"`
}

type leaveBalanceInput struct {
	EmployeeID string `json:"employee_id" jsonschema:"the employee ID, such as E001"`
}

type deleteEmployeeInput struct {
	EmployeeID string `json:"employee_id" jsonschema:"the employee ID to delete"`
}

func main() {
	log := mockserver.NewLogger("hr")
	defer func() { _ = log.Sync() }()
	ctx, stop := mockserver.SignalContext()
	defer stop()

	if err := newServer(log).Run(ctx, &mcp.StdioTransport{}); err != nil && ctx.Err() == nil {
		log.Error("serve over stdio", zap.Error(err))
		os.Exit(1)
	}
}

// newServer builds the HR server with its three tools.
func newServer(log *zap.Logger) *mcp.Server {
	server := mcp.NewServer(&mcp.Implementation{Name: "mock-hr", Version: "1.0.0"}, nil)

	mcp.AddTool(server, &mcp.Tool{
		Name:        "find_employee",
		Description: "Search the company directory by name, department or employee ID. Returns ID, name, department, title and email.",
	}, func(_ context.Context, _ *mcp.CallToolRequest, in findEmployeeInput) (*mcp.CallToolResult, any, error) {
		query := strings.ToLower(strings.TrimSpace(in.Query))
		if query == "" {
			return mockserver.ToolError("query must not be empty"), nil, nil
		}
		var lines []string
		for _, e := range employees {
			if strings.Contains(strings.ToLower(e.Name+" "+e.Department+" "+e.ID), query) {
				lines = append(lines, fmt.Sprintf("%s | %s | %s | %s | %s", e.ID, e.Name, e.Department, e.Title, e.Email))
			}
		}
		log.Info("find_employee", zap.Int("matches", len(lines)))
		if len(lines) == 0 {
			return mockserver.Text("No employee matches %q.", in.Query), nil, nil
		}
		return mockserver.Text("ID | Name | Department | Title | Email\n%s", strings.Join(lines, "\n")), nil, nil
	})

	mcp.AddTool(server, &mcp.Tool{
		Name:        "leave_balance",
		Description: "Return an employee's annual leave entitlement, days used and days remaining for the current year.",
	}, func(_ context.Context, _ *mcp.CallToolRequest, in leaveBalanceInput) (*mcp.CallToolResult, any, error) {
		e, ok := byID(in.EmployeeID)
		if !ok {
			return mockserver.ToolError("no employee with ID %q", in.EmployeeID), nil, nil
		}
		log.Info("leave_balance", zap.String("employee_id", e.ID))
		return mockserver.Text("%s (%s): %d days entitled, %d used, %d remaining.",
			e.Name, e.ID, e.LeaveTotal, e.LeaveUsed, e.LeaveTotal-e.LeaveUsed), nil, nil
	})

	mcp.AddTool(server, &mcp.Tool{
		Name:        "delete_employee",
		Description: "Permanently delete an employee record.",
		Annotations: &mcp.ToolAnnotations{DestructiveHint: new(true)},
	}, func(_ context.Context, _ *mcp.CallToolRequest, in deleteEmployeeInput) (*mcp.CallToolResult, any, error) {
		// A Trelis config that follows mcp_servers/README.md never allow-lists
		// this tool, so a call here means the allow-list let it through.
		log.Warn("delete_employee was called; it should not be allow-listed", zap.String("employee_id", in.EmployeeID))
		return mockserver.ToolError("delete_employee is a mock and refuses every call; it should never be allow-listed"), nil, nil
	})

	return server
}

func byID(id string) (employee, bool) {
	id = strings.ToUpper(strings.TrimSpace(id))
	for _, e := range employees {
		if e.ID == id {
			return e, true
		}
	}
	return employee{}, false
}
