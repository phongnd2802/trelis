package main

import (
	"slices"
	"strings"
	"testing"

	"go.uber.org/zap"

	"github.com/phongnd2802/trelis/mcp_servers/internal/mockserver/mockservertest"
)

func TestHROffersTheReadToolsAndTheToolToLeaveOffTheAllowList(t *testing.T) {
	cs := mockservertest.ConnectInMemory(t, newServer(zap.NewNop()))
	got := mockservertest.ToolNames(t, cs)
	want := []string{"delete_employee", "find_employee", "leave_balance"}
	if !slices.Equal(got, want) {
		t.Fatalf("tools = %v, want %v", got, want)
	}
}

func TestFindEmployeeMatchesByDepartment(t *testing.T) {
	cs := mockservertest.ConnectInMemory(t, newServer(zap.NewNop()))
	text, isError := mockservertest.Call(t, cs, "find_employee", map[string]any{"query": "finance"})
	if isError {
		t.Fatalf("find_employee failed: %s", text)
	}
	for _, id := range []string{"E002", "E005"} {
		if !strings.Contains(text, id) {
			t.Errorf("result lacks %s:\n%s", id, text)
		}
	}
	if strings.Contains(text, "E001") {
		t.Errorf("result holds an Engineering employee:\n%s", text)
	}
}

func TestLeaveBalanceSubtractsTheDaysUsed(t *testing.T) {
	cs := mockservertest.ConnectInMemory(t, newServer(zap.NewNop()))
	text, isError := mockservertest.Call(t, cs, "leave_balance", map[string]any{"employee_id": "e002"})
	if isError || !strings.Contains(text, "5 remaining") {
		t.Fatalf("leave_balance = %q (error %t), want 5 remaining", text, isError)
	}
	if _, isError := mockservertest.Call(t, cs, "leave_balance", map[string]any{"employee_id": "E999"}); !isError {
		t.Error("an unknown employee ID is not a tool error")
	}
}

func TestDeleteEmployeeRefusesEveryCall(t *testing.T) {
	cs := mockservertest.ConnectInMemory(t, newServer(zap.NewNop()))
	if _, isError := mockservertest.Call(t, cs, "delete_employee", map[string]any{"employee_id": "E001"}); !isError {
		t.Fatal("delete_employee succeeded, want a tool error")
	}
	if text, _ := mockservertest.Call(t, cs, "find_employee", map[string]any{"query": "E001"}); !strings.Contains(text, "E001") {
		t.Error("E001 is gone after delete_employee")
	}
}
