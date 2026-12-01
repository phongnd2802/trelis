package service

import (
	"github.com/phongnd2802/trelis/internal/prompts"
	"github.com/phongnd2802/trelis/internal/types"
)

// renderPrompt renders one embedded prompt. A test replaces it to force a
// render error; the embedded set is validated at startup.
var renderPrompt = prompts.Render

// chatTurns renders one embedded prompt into the chat turns an answer or a
// retrieval stage sends.
func chatTurns(name string, vars map[string]any) ([]types.ChatTurn, error) {
	system, user, err := renderPrompt(name, vars)
	if err != nil {
		return nil, err
	}
	return []types.ChatTurn{
		{Role: types.ChatRoleSystem, Content: system},
		{Role: types.ChatRoleUser, Content: user},
	}, nil
}
