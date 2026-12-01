package agent

import (
	"encoding/json"
	"testing"

	"github.com/phongnd2802/trelis/internal/types"
)

func TestToolsetVersionIgnoresOrderAndSchemaFormatting(t *testing.T) {
	alpha := types.ToolDefinition{
		Name:        "alpha",
		Description: "the first tool",
		Parameters:  json.RawMessage(`{"type":"object","properties":{"query":{"type":"string"}}}`),
	}
	beta := types.ToolDefinition{
		Name:        "beta",
		Description: "the second tool",
		Parameters:  json.RawMessage(`{"type":"object"}`),
	}
	want := toolsetVersion([]types.ToolDefinition{alpha, beta})

	if got := toolsetVersion([]types.ToolDefinition{beta, alpha}); got != want {
		t.Errorf("version of reordered tools = %q, want the same %q", got, want)
	}
	reformatted := alpha
	reformatted.Parameters = json.RawMessage(
		`{ "properties": {"query": {"type": "string"}}, "type": "object" }`)
	if got := toolsetVersion([]types.ToolDefinition{reformatted, beta}); got != want {
		t.Errorf("version of a reformatted schema = %q, want the same %q", got, want)
	}
}

func TestToolsetVersionHashesAToolWhoseSchemaIsNotJSON(t *testing.T) {
	definition := types.ToolDefinition{Name: "docs__lookup", Description: "look a document up"}
	nilSchema := toolsetVersion([]types.ToolDefinition{definition})
	if got := toolsetVersion([]types.ToolDefinition{definition}); got != nilSchema {
		t.Errorf("nil schema version = %q then %q, want the same every time", nilSchema, got)
	}

	empty := definition
	empty.Parameters = json.RawMessage{}
	if got := toolsetVersion([]types.ToolDefinition{empty}); got != nilSchema {
		t.Errorf("empty schema version = %q, want the same as no schema %q", got, nilSchema)
	}

	broken := definition
	broken.Parameters = json.RawMessage(`{not json`)
	brokenVersion := toolsetVersion([]types.ToolDefinition{broken})
	if got := toolsetVersion([]types.ToolDefinition{broken}); got != brokenVersion {
		t.Errorf("broken schema version = %q then %q, want the same every time", brokenVersion, got)
	}

	otherBroken := definition
	otherBroken.Parameters = json.RawMessage(`{not json either`)
	if got := toolsetVersion([]types.ToolDefinition{otherBroken}); got == brokenVersion {
		t.Errorf("two different broken schemas hash the same as %q", got)
	}

	object := definition
	object.Parameters = json.RawMessage(`{}`)
	objectVersion := toolsetVersion([]types.ToolDefinition{object})
	for name, got := range map[string]string{"no schema": nilSchema, "broken": brokenVersion} {
		if got == objectVersion {
			t.Errorf("%s and a valid {} schema hash the same", name)
		}
	}
}

func TestToolsetVersionChangesWhenAToolsDescriptionChanges(t *testing.T) {
	definition := types.ToolDefinition{
		Name:        "docs__lookup",
		Description: "look a document up",
		Parameters:  json.RawMessage(`{"type":"object"}`),
	}
	before := toolsetVersion([]types.ToolDefinition{definition})

	definition.Description = "look a document up by its title"
	if got := toolsetVersion([]types.ToolDefinition{definition}); got == before {
		t.Errorf("version stayed %q after the description changed", got)
	}
}
