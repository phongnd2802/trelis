package config

import (
	"fmt"

	"github.com/phongnd2802/trelis/internal/types"
)

// The bounds of the agent settings, named in validation errors and in the
// documented config block.
const (
	minAgentMaxSteps = 1
	maxAgentMaxSteps = 20
)

// Agent configures the Agent Answer loop.
type Agent struct {
	// MaxSteps is how many chat calls may offer tools. When every one of
	// them asked for tools, one more call with no tools offered asks the
	// model to answer from what it found, and the answer says max_steps.
	MaxSteps int `mapstructure:"max_steps"`
}

func init() {
	defaults["agent.max_steps"] = types.AgentMaxStepsDefault
}

// validate reports why the agent settings cannot run as written.
func (a Agent) validate() []error {
	if a.MaxSteps < minAgentMaxSteps || a.MaxSteps > maxAgentMaxSteps {
		return []error{fmt.Errorf("agent.max_steps must be between %d and %d, got %d",
			minAgentMaxSteps, maxAgentMaxSteps, a.MaxSteps)}
	}
	return nil
}
