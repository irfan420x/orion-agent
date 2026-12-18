package messaging

import (
	"strings"
	"testing"

	"github.com/irfan/orion/internal/core"
)

// hcnauto515: custom/auto is a real auto form (custom aggregator
// with explicit base_url), so the switch reply explains it like
// or-free/auto; unrelated /auto routes stay silent.
func TestAutoRouteNoteCustomAuto515(t *testing.T) {
	if note := autoRouteNote("custom/auto"); !strings.Contains(note, "server-side") {
		t.Errorf("autoRouteNote(custom/auto) = %q, want server-side explanation", note)
	}
	for _, route := range []string{"deepseek/auto", "x/auto", "custom/some-model"} {
		if note := autoRouteNote(route); note != "" {
			t.Errorf("autoRouteNote(%q) = %q, want empty", route, note)
		}
	}
}

// hcnauto515: the footer names the routed model on custom
// (aggregator) turns — provider/model consistent with the
// /model card — while normal providers keep tokens-only.
func TestFormatFooterCustomRoutedModel515(t *testing.T) {
	turn := &core.TurnStats{
		Provider: "custom", Model: "vendor/routed-1",
		ServingModels: []string{"vendor/routed-1"},
		Tokens:        1234,
	}
	if got, want := FormatFooter(turn), "— 1,234 tokens · custom/vendor/routed-1"; got != want {
		t.Errorf("FormatFooter(custom routed) = %q, want %q", got, want)
	}
	// Aggregator did not report a concrete model: show the
	// configured auto form, never a guessed model.
	turn2 := &core.TurnStats{Provider: "custom", Model: "auto", Tokens: 10}
	if got, want := FormatFooter(turn2), "— 10 tokens · custom/auto"; got != want {
		t.Errorf("FormatFooter(custom auto) = %q, want %q", got, want)
	}
	// Normal provider: unchanged tokens-only footer.
	turn3 := &core.TurnStats{Provider: "deepseek", Model: "deepseek-flash", Tokens: 10}
	if got, want := FormatFooter(turn3), "— 10 tokens"; got != want {
		t.Errorf("FormatFooter(deepseek) = %q, want %q", got, want)
	}
}
