package agent

import (
	"fmt"

	"github.com/phongnd2802/trelis/internal/types"
	"github.com/phongnd2802/trelis/internal/types/interfaces"
)

// Registry is the set of tools an Agent Answer may call. Later tickets add
// the graph and wiki tools and the MCP server over the same registry, so a
// new capability is one more tool passed to NewRegistry.
type Registry struct {
	tools  []interfaces.AgentTool
	byName map[string]interfaces.AgentTool
}

// NewRegistry returns a registry offering tools in the order given. A nil
// tool or a name registered twice panics: both are wiring bugs at startup.
func NewRegistry(tools ...interfaces.AgentTool) *Registry {
	r := &Registry{
		tools:  make([]interfaces.AgentTool, 0, len(tools)),
		byName: make(map[string]interfaces.AgentTool, len(tools)),
	}
	for _, tool := range tools {
		if tool == nil {
			panic("agent.NewRegistry: nil tool")
		}
		if _, duplicate := r.byName[tool.Name()]; duplicate {
			panic(fmt.Sprintf("agent.NewRegistry: tool %q registered twice", tool.Name()))
		}
		r.tools = append(r.tools, tool)
		r.byName[tool.Name()] = tool
	}
	return r
}

// Definitions returns the tools as the chat role's function definitions, in
// registration order. A tool that needs a Tool Approval is left out unless
// includeApprovalRequired is set, so a JSON Agent Answer, which has no channel
// for an approval request, never offers one.
func (r *Registry) Definitions(includeApprovalRequired bool) []types.ToolDefinition {
	definitions := make([]types.ToolDefinition, 0, len(r.tools))
	for _, tool := range r.tools {
		if !includeApprovalRequired && requiresApproval(tool) {
			continue
		}
		definitions = append(definitions, types.ToolDefinition{
			Name:        tool.Name(),
			Description: tool.Description(),
			Parameters:  tool.Parameters(),
		})
	}
	return definitions
}

// Lookup returns the tool with this name.
func (r *Registry) Lookup(name string) (interfaces.AgentTool, bool) {
	tool, ok := r.byName[name]
	return tool, ok
}

// requiresApproval reports whether tool waits for a Tool Approval before it
// runs. A tool that does not implement interfaces.ApprovalRequired never
// needs one.
func requiresApproval(tool interfaces.AgentTool) bool {
	approval, ok := tool.(interfaces.ApprovalRequired)
	return ok && approval.RequiresApproval()
}
