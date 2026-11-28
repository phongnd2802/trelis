package config

import (
	"fmt"

	"github.com/phongnd2802/trelis/internal/types"
)

// The bounds of the conversation settings, named in validation errors and in
// the documented config block.
const (
	minConversationHistoryMaxTurns = 1
	maxConversationHistoryMaxTurns = 200
	minConversationHistoryBudget   = 1000
	maxConversationHistoryBudget   = 100000
)

// Conversation configures what a follow-up question carries from earlier
// turns: how many are loaded, how many are kept verbatim, and how long the
// summary replacing the rest may be.
type Conversation struct {
	// HistoryMaxTurns is how many recent turns of a Conversation a follow-up
	// loads; turns whose source Documents are no longer readable are dropped
	// after loading.
	HistoryMaxTurns int `mapstructure:"history_max_turns"`
	// HistoryBudget is the most runes the turns kept verbatim may total,
	// newest first and with the latest always kept, and, separately, the most
	// runes of the summary that replaces the older turns. The rewrite prompt
	// can therefore carry up to about twice the budget.
	HistoryBudget int `mapstructure:"history_budget"`
}

func init() {
	defaults["conversation.history_max_turns"] = types.ConversationHistoryMaxTurnsDefault
	defaults["conversation.history_budget"] = types.ConversationHistoryBudgetDefault
}

// validate reports why the conversation settings cannot run as written.
func (c Conversation) validate() []error {
	var errs []error
	if c.HistoryMaxTurns < minConversationHistoryMaxTurns || c.HistoryMaxTurns > maxConversationHistoryMaxTurns {
		errs = append(errs, fmt.Errorf("conversation.history_max_turns must be between %d and %d, got %d",
			minConversationHistoryMaxTurns, maxConversationHistoryMaxTurns, c.HistoryMaxTurns))
	}
	if c.HistoryBudget < minConversationHistoryBudget || c.HistoryBudget > maxConversationHistoryBudget {
		errs = append(errs, fmt.Errorf("conversation.history_budget must be between %d and %d, got %d",
			minConversationHistoryBudget, maxConversationHistoryBudget, c.HistoryBudget))
	}
	return errs
}
