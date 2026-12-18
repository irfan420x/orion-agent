package messaging

import (
	"strings"
	"testing"
	"time"

	"github.com/irfan/orion/internal/core"
)

// Footer slimming: sandbox/redaction trust state is log-only now
// (turn log sandbox=/redaction= tags). Whatever the stamped
// trust state, the user-facing footer shows tokens + cache hit
// (plus the routed model on custom aggregator turns).
func TestFormatFooterTrustSegment(t *testing.T) {
	base := core.TurnStats{Provider: "deepseek", Model: "deepseek-chat", Tokens: 1240, Steps: 3, Duration: 4200 * time.Millisecond}
	for _, tc := range []struct {
		name  string
		apply func(*core.TurnStats)
	}{
		{"unstamped", func(s *core.TurnStats) {}},
		{"sandbox on", func(s *core.TurnStats) { s.TrustState, s.SandboxOn, s.RedactionOn = true, true, true }},
		{"sandbox unavailable", func(s *core.TurnStats) {
			s.TrustState, s.SandboxOn, s.SandboxUnavailable, s.RedactionOn = true, true, true, true
		}},
		{"sandbox off + memories", func(s *core.TurnStats) {
			s.TrustState, s.RedactionOn, s.MemoriesUsed = true, true, 2
		}},
	} {
		stats := base
		tc.apply(&stats)
		got := FormatFooter(&stats)
		if want := "— 1,240 tokens"; got != want {
			t.Errorf("%s: got %q, want %q", tc.name, got, want)
		}
		if strings.Contains(got, "\n") {
			t.Errorf("%s: footer must stay one line: %q", tc.name, got)
		}
	}
}
