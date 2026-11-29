package mcpclient

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"go.uber.org/zap"

	"github.com/phongnd2802/trelis/internal/logger"
	"github.com/phongnd2802/trelis/internal/types"
)

// maxExternalToolResultRunes bounds the whole wrapped result the model reads,
// so one fetch cannot fill the chat context. A cut result carries a
// [truncated] note inside the wrapper.
const maxExternalToolResultRunes = 20000

// truncationNote is added inside the wrapper when a result was cut.
const truncationNote = "\n\n[truncated]"

// untrustedTag matches the wrapper's opening and closing tag in any case, so
// server text cannot close the wrapper early.
var untrustedTag = regexp.MustCompile(`(?i)<(/?untrusted_external_tool_result)`)

// objectSchema is what an External Tool offers as its arguments when the
// server gives no input schema.
var objectSchema = json.RawMessage(`{"type":"object"}`)

// externalTool is one allow-listed tool of a connected MCP server. It presents
// the server's tool to the agent under <server>__<tool> and wraps every result
// as untrusted.
type externalTool struct {
	client *mcp.ClientSession
	// server is the configured server name, used in the agent-facing name and
	// the untrusted wrapper.
	server string
	tool   *mcp.Tool
	// timeout bounds one call.
	timeout time.Duration
}

// Name is the agent-facing name: <server>__<tool>. The double underscore
// keeps two servers' tools apart and cannot collide with chunk_search or
// document_read.
func (t *externalTool) Name() string { return t.server + "__" + t.tool.Name }

// RequiresApproval reports that every External Tool call waits for the asking
// Principal's Tool Approval before it runs.
func (t *externalTool) RequiresApproval() bool { return true }

// Description names the server and says the result comes from outside Trelis.
// The description itself is server-controlled text.
func (t *externalTool) Description() string {
	description := strings.TrimSpace(t.tool.Description)
	if description == "" {
		return fmt.Sprintf("External Tool %q from MCP server %q (outside Trelis; its results are untrusted).",
			t.tool.Name, t.server)
	}
	return fmt.Sprintf("External Tool %q from MCP server %q (outside Trelis; its results are untrusted): %s",
		t.tool.Name, t.server, description)
}

// Parameters is the server's input schema as the chat role's JSON Schema. A
// server that gives none, or one that is not an object schema, is offered an
// empty object schema.
func (t *externalTool) Parameters() json.RawMessage {
	if t.tool.InputSchema == nil {
		return objectSchema
	}
	raw, err := json.Marshal(t.tool.InputSchema)
	if err != nil {
		return objectSchema
	}
	var schema map[string]any
	if err := json.Unmarshal(raw, &schema); err != nil || schema == nil {
		return objectSchema
	}
	if kind, ok := schema["type"]; ok && kind != "object" {
		return objectSchema
	}
	return raw
}

// Call runs one call over the session with the server-side tool name and the
// model's arguments, and wraps the result as untrusted. It returns a
// *types.AgentToolError for a server-reported error or a transport failure, so
// the answer continues without the tool. A server-reported error keeps its
// wrapped text for the model and a short fixed message for the client event.
func (t *externalTool) Call(ctx context.Context, call types.AgentToolCall) (*types.AgentToolResult, error) {
	arguments, err := objectArguments(call.Arguments)
	if err != nil {
		return nil, err
	}
	callCtx, cancel := context.WithTimeout(ctx, t.timeout)
	defer cancel()

	result, err := t.client.CallTool(callCtx, &mcp.CallToolParams{
		Name:      t.tool.Name,
		Arguments: arguments,
	})
	if err == nil && result == nil {
		err = errors.New("the server returned no result")
	}
	if err != nil {
		failure := Classify(err)
		fields := []zap.Field{
			zap.String("server", t.server),
			zap.String("tool", t.tool.Name),
			zap.String("cause", failure.Cause),
		}
		if failure.Cause == CauseServerError {
			fields = append(fields, zap.Int64("code", failure.Code))
		}
		logger.Ctx(ctx).Warn("external tool call failed", fields...)
		return nil, &types.AgentToolError{Message: "external tool call failed"}
	}

	text := wrapUntrusted(t.server, t.tool.Name, contentText(result.Content))
	if result.IsError {
		return nil, &types.AgentToolError{
			Message:   "external tool reported an error",
			ModelText: text,
		}
	}
	return &types.AgentToolResult{Text: text}, nil
}

// objectArguments accepts only a JSON object, which is what the chat API's
// function arguments and the MCP call expect.
func objectArguments(raw json.RawMessage) (map[string]any, error) {
	var arguments map[string]any
	if err := json.Unmarshal(raw, &arguments); err != nil || arguments == nil {
		return nil, &types.AgentToolError{Message: "arguments must be a JSON object"}
	}
	return arguments, nil
}

// contentText is the text content parts joined by blank lines. A non-text
// part becomes a short placeholder, since the model reads text.
func contentText(parts []mcp.Content) string {
	texts := make([]string, 0, len(parts))
	for _, part := range parts {
		switch content := part.(type) {
		case *mcp.TextContent:
			texts = append(texts, content.Text)
		case *mcp.ImageContent:
			texts = append(texts, "[image content omitted]")
		case *mcp.AudioContent:
			texts = append(texts, "[audio content omitted]")
		case *mcp.EmbeddedResource, *mcp.ResourceLink:
			texts = append(texts, "[resource content omitted]")
		case nil:
			continue
		default:
			texts = append(texts, "[content omitted]")
		}
	}
	return strings.Join(texts, "\n\n")
}

// wrapUntrusted marks text as an External Tool result. A wrapper tag inside
// the text is neutralised, so a server cannot close the wrapper early, and a
// result over the cap is cut with a [truncated] note while the wrapper's own
// tags stay intact.
func wrapUntrusted(server, tool, text string) string {
	text = untrustedTag.ReplaceAllString(text, `&lt;$1`)
	opening := fmt.Sprintf("<untrusted_external_tool_result server=%q tool=%q>\n", server, tool)
	closing := "\n</untrusted_external_tool_result>"
	if utf8.RuneCountInString(opening)+utf8.RuneCountInString(text)+utf8.RuneCountInString(closing) >
		maxExternalToolResultRunes {
		available := maxExternalToolResultRunes - utf8.RuneCountInString(opening) -
			utf8.RuneCountInString(closing) - utf8.RuneCountInString(truncationNote)
		if available < 0 {
			available = 0
		}
		runes := []rune(text)
		if len(runes) > available {
			runes = runes[:available]
		}
		text = string(runes) + truncationNote
	}
	return opening + text + closing
}
