// M-F10 (P3-11): the footer marks estimated token counts as
// estimated; provider-reported counts render exactly as before.
package messaging

import (
	"strings"
	"testing"
	"time"

	"github.com/irfan/orion/internal/core"
	"github.com/irfan/orion/internal/model"
)

func TestFooterMarksEstimatedUsage(t *testing.T) {
	stats := &core.TurnStats{Model: "m", Tokens: 100, Steps: 1, Duration: time.Second,
		UsageSource: model.UsageSourceEstimated}
	if got := FormatFooter(stats); !strings.Contains(got, "100 tokens (est.)") {
		t.Errorf("footer = %q, want estimated marker", got)
	}
	stats.UsageSource = model.UsageSourceProvider
	if got := FormatFooter(stats); strings.Contains(got, "est.") {
		t.Errorf("footer = %q, provider-reported must not be marked estimated", got)
	}
	stats.UsageSource = ""
	if got := FormatFooter(stats); strings.Contains(got, "est.") {
		t.Errorf("footer = %q, unknown source renders as before", got)
	}
}

// Footer slimming: serving models are log-only now (turn log
// model=/models= tags) — on a non-custom turn like this fixture
// the footer names no model, just tokens + cache hit; custom
// aggregator turns name the routed model (footerdocs550).
func TestFooterListsServingModels(t *testing.T) {
	stats := &core.TurnStats{Model: "vendor/model-b", Tokens: 330, Steps: 2, Duration: time.Second,
		ServingModels: []string{"vendor/model-a", "vendor/model-b"}}
	if got, want := FormatFooter(stats), "— 330 tokens"; got != want {
		t.Errorf("footer = %q, want %q (no model names user-facing)", got, want)
	}
}
