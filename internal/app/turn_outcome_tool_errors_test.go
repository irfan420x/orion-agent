package app

import (
	"bytes"
	"log"
	"strings"
	"testing"

	"github.com/irfan/orion/internal/core"
)

// D: the turn log never writes outcome=ok for a turn whose tool
// calls errored, even when the turn itself recovered and
// answered (turnErr == nil). Model/steps/latency/sandbox/
// redaction stay in this log line now that the user-facing
// footer shows tokens + cache hit (plus the routed model on
// custom aggregator turns; footerdocs550).
func TestTurnUsageLogToolErrorsNeverOutcomeOK(t *testing.T) {
	var buf bytes.Buffer
	a := &App{Logger: log.New(&buf, "", 0)}
	a.logTurnUsage(7, &core.TurnStats{
		Model: "m1", Provider: "p1", Tokens: 100, PromptTokens: 90,
		CompletionTokens: 10, CacheHitTokens: 80, CacheReported: true,
		Steps: 3, ToolCalls: 4, ToolErrors: 2,
		TrustState: true, SandboxOn: true, RedactionOn: false,
	}, nil)
	line := buf.String()
	for _, want := range []string{
		"outcome=error", "first_error=tool", "tool_errors=2",
		"model=m1", "steps=3", "latency=", "sandbox=on", "redaction=off",
	} {
		if !strings.Contains(line, want) {
			t.Errorf("turn log missing %q:\n%s", want, line)
		}
	}
	if strings.Contains(line, "outcome=ok") {
		t.Errorf("turn log claims outcome=ok with tool_errors=2:\n%s", line)
	}
}
