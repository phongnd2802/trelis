package service

import (
	"errors"
	"testing"
)

func TestAnswerTurnsReturnsARenderError(t *testing.T) {
	renderErr := errors.New(`prompts: render "answer" user failed`)
	original := renderPrompt
	renderPrompt = func(string, map[string]any) (string, string, error) {
		return "", "", renderErr
	}
	t.Cleanup(func() { renderPrompt = original })

	_, err := answerTurns("Thuế TNCN là gì?", nil)
	if !errors.Is(err, renderErr) {
		t.Errorf("answerTurns error = %v, want the render error", err)
	}
}
