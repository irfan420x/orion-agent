package messaging

import (
	"testing"
	"time"

	"github.com/irfan/orion/internal/core"
)

// Footer slimming: the soft step budget and pre-turn estimate
// are log-only now (turn log est_prompt=/soft_steps= tags). A
// plan, no plan, disabled, or over-budget all render the same
// tokens + cache hit footer (plus the routed model on custom
// aggregator turns; footerdocs550).
func TestFormatFooterTurnPlan(t *testing.T) {
	base := core.TurnStats{Provider: "deepseek", Model: "deepseek-chat", Tokens: 1240, Steps: 3, Duration: 4200 * time.Millisecond}
	for _, tc := range []struct {
		name  string
		apply func(*core.TurnStats)
	}{
		{"no plan", func(s *core.TurnStats) {}},
		{"with plan", func(s *core.TurnStats) { s.SoftStepBudget, s.EstPromptTokens = 8, 10530 }},
		{"disabled", func(s *core.TurnStats) { s.SoftStepBudget = -1 }},
		{"over soft budget", func(s *core.TurnStats) {
			s.SoftStepBudget, s.EstPromptTokens, s.Steps = 8, 10530, 11
		}},
	} {
		stats := base
		tc.apply(&stats)
		if got, want := FormatFooter(&stats), "— 1,240 tokens"; got != want {
			t.Errorf("%s: got %q, want %q", tc.name, got, want)
		}
	}
}
