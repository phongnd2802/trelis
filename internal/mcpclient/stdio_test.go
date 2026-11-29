package mcpclient

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/phongnd2802/trelis/internal/config"
)

// TestDialStopsAStdioCommandWhenConnectFails guards the go-sdk's cleanup: a
// failed connect closes the CommandTransport before Dial returns, so the
// process is gone once Dial returns its error. The shell writes its PID and
// then becomes sleep, so the PID is the process the transport started; the
// short grace only covers the OS finishing the exit.
func TestDialStopsAStdioCommandWhenConnectFails(t *testing.T) {
	pidFile := filepath.Join(t.TempDir(), "server.pid")
	timeout := 200 * time.Millisecond
	_, err := Dial(context.Background(), config.MCPServer{
		Name:      "silent",
		Transport: config.MCPTransportStdio,
		Command:   "sh",
		Args:      []string{"-c", fmt.Sprintf("echo $$ > %q; exec sleep 30", pidFile)},
		Tools:     []string{"fetch"},
		Timeout:   &timeout,
	})
	if err == nil {
		t.Fatal("Dial = nil, want a connect failure")
	}
	waitForProcessExit(t, readPID(t, pidFile), time.Second)
}

func readPID(t *testing.T, path string) int {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read helper pid: %v", err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil {
		t.Fatalf("parse helper pid %q: %v", raw, err)
	}
	return pid
}

func waitForProcessExit(t *testing.T, pid int, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		err := syscall.Kill(pid, 0)
		if errors.Is(err, syscall.ESRCH) {
			return
		}
		if err != nil && !errors.Is(err, syscall.EPERM) {
			t.Fatalf("probe process %d: %v", pid, err)
		}
		if time.Now().After(deadline) {
			_ = syscall.Kill(pid, syscall.SIGKILL)
			t.Fatalf("stdio server process %d is still alive after %v", pid, timeout)
		}
		time.Sleep(20 * time.Millisecond)
	}
}
