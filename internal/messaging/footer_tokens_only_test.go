package messaging

import (
	"strings"
	"testing"
	"time"

	"github.com/irfan/orion/internal/core"
)

// Footer contract (normal providers): tokens + cache hit are
// user-facing; a custom aggregator turn also names its routed
// model (hcnauto515/523). Pre-turn estimate, steps, duration,
// sandbox and redaction stay in the daemon turn log, never in
// the reply.
func TestFormatFooterTokensAndCacheOnly(t *testing.T) {
	stats := &core.TurnStats{
		Model: "deepseek-chat", Provider: "deepseek",
		ServingModels:  []string{"vendor/model-a", "vendor/model-b"},
		Tokens:         10534,
		PromptTokens:   10530,
		CacheHitTokens: 10527,
		CacheReported:  true,
		Steps:          11, SoftStepBudget: 8, EstPromptTokens: 10530,
		Duration:   42 * time.Second,
		TrustState: true, SandboxOn: true, RedactionOn: true,
		MemoriesUsed: 3,
	}
	got := FormatFooter(stats)
	want := "— 10,534 tokens (prompt 10,530, 10,527 cached)"
	if got != want {
		t.Fatalf("FormatFooter = %q, want %q", got, want)
	}
	for _, banned := range []string{"deepseek", "model-a", "steps", "pre-turn", "42", "sandbox", "redaction", "memor"} {
		if strings.Contains(got, banned) {
			t.Errorf("footer %q must not contain %q", got, banned)
		}
	}

	plain := &core.TurnStats{Model: "m", Tokens: 1240, Steps: 3, Duration: time.Second}
	if got, want := FormatFooter(plain), "— 1,240 tokens"; got != want {
		t.Errorf("FormatFooter without cache = %q, want %q", got, want)
	}
}
