package agent

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"slices"
	"strings"

	"github.com/phongnd2802/trelis/internal/types"
)

// toolsetVersion is the fingerprint of the tools an Agent Answer offers: the
// first 8 hex characters of the sha256 over the tools sorted by name, each
// with its description and canonicalized input schema. A registry reordered in
// code or a schema whose keys moved hashes the same; a changed description,
// such as an External Tool's after its MCP server changed, hashes differently.
func toolsetVersion(definitions []types.ToolDefinition) string {
	type tool struct {
		Name        string          `json:"name"`
		Description string          `json:"description"`
		Parameters  json.RawMessage `json:"parameters"`
	}
	tools := make([]tool, len(definitions))
	for i, definition := range definitions {
		tools[i] = tool{
			Name:        definition.Name,
			Description: definition.Description,
			Parameters:  canonicalJSON(definition.Parameters),
		}
	}
	slices.SortFunc(tools, func(a, b tool) int { return strings.Compare(a.Name, b.Name) })
	content, err := json.Marshal(tools)
	if err != nil {
		// Every field is a string or valid JSON, which always marshal.
		panic("agent: encode toolset: " + err.Error())
	}
	sum := sha256.Sum256(content)
	return hex.EncodeToString(sum[:])[:8]
}

// canonicalJSON re-encodes a JSON value so key order and whitespace no longer
// affect its hash. A value that is not JSON — nil, empty, or a schema a
// third-party MCP server sent broken — is encoded as a JSON string of its
// bytes: that is valid JSON, so a version never panics on one, and two
// different raw values still hash differently.
func canonicalJSON(raw json.RawMessage) json.RawMessage {
	var value any
	if err := json.Unmarshal(raw, &value); err == nil {
		// A value decoded from JSON always marshals again.
		canonical, _ := json.Marshal(value)
		return canonical
	}
	encoded, _ := json.Marshal(string(raw))
	return encoded
}
