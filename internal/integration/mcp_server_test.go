//go:build integration

package integration

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/phongnd2802/trelis/internal/models/modeltest"
)

// mcpServerView is one item of GET /mcp-servers.
type mcpServerView struct {
	Name         string   `json:"name"`
	Source       string   `json:"source"`
	Transport    string   `json:"transport"`
	URL          string   `json:"url"`
	Timeout      string   `json:"timeout"`
	Tools        []string `json:"tools"`
	Status       string   `json:"status"`
	MissingTools []string `json:"missing_tools"`
	LastError    *struct {
		Cause string `json:"cause"`
		Code  int64  `json:"code"`
	} `json:"last_error"`
	Auth struct {
		Kind            string `json:"kind"`
		HeaderName      string `json:"header_name"`
		HeaderValueSet  bool   `json:"header_value_set"`
		ClientID        string `json:"client_id"`
		ClientSecretSet bool   `json:"client_secret_set"`
		OAuthConnected  bool   `json:"oauth_connected"`
	} `json:"auth"`
}

// mcpServerEnvelope is the response of one MCP server request.
type mcpServerEnvelope struct {
	Success bool          `json:"success"`
	Data    mcpServerView `json:"data"`
}

// mcpServerListEnvelope is the response of GET /mcp-servers.
type mcpServerListEnvelope struct {
	Success bool            `json:"success"`
	Data    []mcpServerView `json:"data"`
}

// mcpTestEnvelope is the response of POST /mcp-servers/test.
type mcpTestEnvelope struct {
	Success bool `json:"success"`
	Data    struct {
		Tools []struct {
			Name        string `json:"name"`
			Description string `json:"description"`
		} `json:"tools"`
	} `json:"data"`
}

// sendJSON sends one MCP server request with an optional JSON body.
func sendJSON(t *testing.T, tr *trelis, method, path, key string, body any) *http.Response {
	t.Helper()
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		reader = strings.NewReader(string(raw))
	}
	req, err := http.NewRequest(method, tr.url+path, reader)
	if err != nil {
		t.Fatal(err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Authorization", "Bearer "+key)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	t.Cleanup(func() { _ = resp.Body.Close() })
	return resp
}

// readBody reads a response body once.
func readBody(t *testing.T, resp *http.Response) []byte {
	t.Helper()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read response body: %v", err)
	}
	return body
}

// decodeMCPServer decodes one MCP server envelope.
func decodeMCPServer(t *testing.T, resp *http.Response) mcpServerEnvelope {
	t.Helper()
	var envelope mcpServerEnvelope
	if err := json.NewDecoder(resp.Body).Decode(&envelope); err != nil {
		t.Fatalf("decode the MCP server response: %v", err)
	}
	return envelope
}

// offeredTools is the function names one recorded chat request offered.
func offeredTools(t *testing.T, tr *trelis, index int) []string {
	t.Helper()
	requests := tr.provider.Requests(modeltest.ChatCompletions)
	if index >= len(requests) {
		t.Fatalf("chat requests = %d, want request %d", len(requests), index)
	}
	return chatTools(t, requests[index].Body)
}

// TestAnOperatorManagesMCPHTTPServersWithoutARestart is the end-to-end case
// for ADR-0012: an operator lists a YAML server read-only, creates a stored
// HTTP server, sees its tool offered to the next Agent Answer, deletes it and
// sees the tool gone from the answer after that. A non-operator gets the same
// 404 as an unknown route, a YAML name cannot be changed, and a test
// connection reports the tools the server offers.
func TestAnOperatorManagesMCPHTTPServersWithoutARestart(t *testing.T) {
	recorder := &mcpCallRecorder{}
	httpServer := startMCPTestServer(t, recorder)
	yamlRecorder := &mcpCallRecorder{}
	yamlServer := startMCPTestServer(t, yamlRecorder)
	const (
		serverName = "docs"
		toolName   = "lookup"
		agentTool  = serverName + "__" + toolName
	)
	tr := startWithMCP(t, fmt.Sprintf(`
mcp:
  servers:
    - name: yaml
      transport: http
      url: %s/mcp
      tools: [%s]
      timeout: 5s
`, yamlServer.URL, toolName))
	root := tr.operatorKey(t, "root")
	alice := tr.principalKey(t, "alice")

	// A test connection reports every tool the server offers.
	tested := tr.post(t, "/mcp-servers/test", root, map[string]any{
		"url": httpServer.URL + "/mcp", "timeout": "5s",
	})
	if tested.StatusCode != http.StatusOK {
		t.Fatalf("POST /mcp-servers/test = %d %s, want 200", tested.StatusCode, readBody(t, tested))
	}
	var testResult mcpTestEnvelope
	if err := json.NewDecoder(tested.Body).Decode(&testResult); err != nil {
		t.Fatalf("decode the test connection: %v", err)
	}
	var names []string
	for _, tool := range testResult.Data.Tools {
		names = append(names, tool.Name)
	}
	if len(names) != 2 || names[0] != "lookup" || names[1] != "unlisted" {
		t.Errorf("offered tools = %v, want lookup then unlisted", names)
	}
	if testResult.Data.Tools[0].Description != "Look up a code." {
		t.Errorf("lookup description = %q, want the server's", testResult.Data.Tools[0].Description)
	}

	// The operator creates a stored HTTP server; its tool is applied at once.
	created := tr.post(t, "/mcp-servers", root, map[string]any{
		"name": serverName, "url": httpServer.URL + "/mcp",
		"tools": []string{toolName}, "timeout": "5s",
	})
	if created.StatusCode != http.StatusCreated {
		t.Fatalf("POST /mcp-servers = %d %s, want 201", created.StatusCode, readBody(t, created))
	}
	item := decodeMCPServer(t, created).Data
	if item.Name != serverName || item.Source != "api" || item.Transport != "http" ||
		item.URL != httpServer.URL+"/mcp" || item.Timeout != "5s" ||
		item.Status != "connected" || len(item.MissingTools) != 0 || item.LastError != nil {
		t.Errorf("created server = %+v, want the connected stored server", item)
	}

	// The list has the YAML server first and the stored one after it.
	listed := tr.get(t, "/mcp-servers", root)
	if listed.StatusCode != http.StatusOK {
		t.Fatalf("GET /mcp-servers = %d %s, want 200", listed.StatusCode, readBody(t, listed))
	}
	var list mcpServerListEnvelope
	if err := json.NewDecoder(listed.Body).Decode(&list); err != nil {
		t.Fatalf("decode the server list: %v", err)
	}
	if len(list.Data) != 2 || list.Data[0].Name != "yaml" || list.Data[0].Source != "config" ||
		list.Data[0].URL != yamlServer.URL+"/mcp" || list.Data[1].Name != serverName ||
		list.Data[1].Source != "api" {
		t.Errorf("server list = %+v, want the YAML server then the stored one", list.Data)
	}

	// A non-operator learns nothing: the same 404 as an unknown route.
	nonOperator := tr.get(t, "/mcp-servers", alice)
	nonOperatorBody := readBody(t, nonOperator)
	unknown := tr.get(t, "/nope", alice)
	unknownBody := readBody(t, unknown)
	if nonOperator.StatusCode != http.StatusNotFound || string(nonOperatorBody) != string(unknownBody) ||
		nonOperator.Header.Get("Content-Type") != unknown.Header.Get("Content-Type") {
		t.Errorf("a non-operator's GET = %d %q (%s), want the unknown route's %d %q",
			nonOperator.StatusCode, nonOperatorBody, nonOperator.Header.Get("Content-Type"),
			unknown.StatusCode, unknownBody)
	}

	// A YAML name is read-only on every write route.
	for _, tc := range []struct {
		name   string
		method string
		path   string
		body   any
	}{
		{"create", http.MethodPost, "/mcp-servers",
			map[string]any{"name": "yaml", "url": httpServer.URL + "/mcp", "tools": []string{toolName}}},
		{"update", http.MethodPut, "/mcp-servers/yaml",
			map[string]any{"url": httpServer.URL + "/mcp", "tools": []string{toolName}}},
		{"delete", http.MethodDelete, "/mcp-servers/yaml", nil},
	} {
		resp := sendJSON(t, tr, tc.method, tc.path, root, tc.body)
		if resp.StatusCode != http.StatusConflict {
			t.Errorf("%s a YAML name = %d %s, want 409", tc.name, resp.StatusCode, readBody(t, resp))
		}
	}

	// The next Agent Answer offers the stored tool without a restart.
	tr.provider.Reply(modeltest.Any(), modeltest.Text("Nothing to look up."))
	before := len(tr.provider.Requests(modeltest.ChatCompletions))
	answer := tr.streamAnswer(t, context.Background(), alice, map[string]any{
		"query": "Mã tra cứu là gì?", "mode": "agent",
	})
	if answer.StatusCode != http.StatusOK {
		t.Fatalf("POST /answer = %d %s, want 200", answer.StatusCode, readBody(t, answer))
	}
	_ = collectAnswerStream(t, answer.Body)
	_ = answer.Body.Close()
	offered := offeredTools(t, tr, before)
	if !slices.Contains(offered, agentTool) || !slices.Contains(offered, "yaml__"+toolName) {
		t.Errorf("offered tools = %v, want both the stored and the YAML server's tools", offered)
	}

	// Deleting it removes the tool from the answer after that.
	deleted := sendJSON(t, tr, http.MethodDelete, "/mcp-servers/"+serverName, root, nil)
	if deleted.StatusCode != http.StatusNoContent {
		t.Fatalf("DELETE /mcp-servers/%s = %d %s, want 204", serverName, deleted.StatusCode, readBody(t, deleted))
	}
	before = len(tr.provider.Requests(modeltest.ChatCompletions))
	answer = tr.streamAnswer(t, context.Background(), alice, map[string]any{
		"query": "Mã tra cứu là gì?", "mode": "agent",
	})
	if answer.StatusCode != http.StatusOK {
		t.Fatalf("POST /answer after delete = %d %s, want 200", answer.StatusCode, readBody(t, answer))
	}
	_ = collectAnswerStream(t, answer.Body)
	_ = answer.Body.Close()
	offered = offeredTools(t, tr, before)
	if slices.Contains(offered, agentTool) {
		t.Errorf("offered tools after delete = %v, want %q gone", offered, agentTool)
	}
	if !slices.Contains(offered, "yaml__"+toolName) {
		t.Errorf("offered tools after delete = %v, want the YAML server's tool kept", offered)
	}

	// An unreachable test connection is a 502 naming only the fixed cause,
	// never the endpoint or the server's own error text.
	failed := tr.post(t, "/mcp-servers/test", root, map[string]any{
		"url": "http://127.0.0.1:1/mcp", "timeout": "1s",
	})
	if failed.StatusCode != http.StatusBadGateway {
		t.Fatalf("a failed test connection = %d %s, want 502", failed.StatusCode, readBody(t, failed))
	}
	var errorBody struct {
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.NewDecoder(failed.Body).Decode(&errorBody); err != nil {
		t.Fatalf("decode the failed test response: %v", err)
	}
	if !strings.HasPrefix(errorBody.Error.Message, "could not connect to the MCP server: ") ||
		strings.Contains(errorBody.Error.Message, "127.0.0.1") ||
		strings.Contains(errorBody.Error.Message, "refused") {
		t.Errorf("failed test message = %q, want the fixed prefix and the classified cause only",
			errorBody.Error.Message)
	}
}
