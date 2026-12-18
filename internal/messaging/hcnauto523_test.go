package messaging

import (
	"strings"
	"testing"

	"github.com/irfan/orion/internal/core"
)

// hcnauto523 (Vega hcnauto515 659c1090 residual 2): a
// multi-model custom turn must name every distinct serving
// model in the footer, not only the last; duplicates and
// blanks collapse, order is first-served order.
func TestFormatFooterCustomMultiModel523(t *testing.T) {
	turn := &core.TurnStats{
		Provider:      "custom",
		Model:         "auto",
		ServingModels: []string{"vendor/a", "vendor/b", "vendor/a", " ", "vendor/c"},
		Tokens:        100,
	}
	if got, want := FormatFooter(turn), "— 100 tokens · custom/vendor/a+vendor/b+vendor/c"; got != want {
		t.Errorf("FormatFooter(multi-model) = %q, want %q", got, want)
	}
	// Single distinct model repeated: unchanged single form.
	turn2 := &core.TurnStats{
		Provider:      "custom",
		Model:         "auto",
		ServingModels: []string{"vendor/a", "vendor/a"},
		Tokens:        10,
	}
	if got, want := FormatFooter(turn2), "— 10 tokens · custom/vendor/a"; got != want {
		t.Errorf("FormatFooter(single distinct) = %q, want %q", got, want)
	}
}

// hcnauto523 residual 2 edge: empty configured model and no
// serving report must not guess custom/auto (the entry may be
// pinned concrete) — bare custom only. Configured auto form
// and normal providers stay exactly as before.
func TestFormatFooterCustomEmptyModel523(t *testing.T) {
	turn := &core.TurnStats{Provider: "custom", Tokens: 10}
	if got, want := FormatFooter(turn), "— 10 tokens · custom"; got != want {
		t.Errorf("FormatFooter(custom empty) = %q, want %q", got, want)
	}
	turn2 := &core.TurnStats{Provider: "custom", Model: "auto", Tokens: 10}
	if got, want := FormatFooter(turn2), "— 10 tokens · custom/auto"; got != want {
		t.Errorf("FormatFooter(custom auto) = %q, want %q", got, want)
	}
	turn3 := &core.TurnStats{Provider: "deepseek", Model: "deepseek-flash", Tokens: 10}
	if got, want := FormatFooter(turn3), "— 10 tokens"; got != want {
		t.Errorf("FormatFooter(deepseek) = %q, want %q", got, want)
	}
}

// hcnauto523 residual 3: autoRouteNote names the actual form
// switched to; bare auto covers the custom-fallback case.
// Unrelated /auto routes stay silent.
func TestAutoRouteNoteForms523(t *testing.T) {
	cases := []struct{ route, want string }{
		{"custom/auto", "custom aggregator"},
		{"or-free/auto", "or-free aggregator"},
		{"openrouter/auto", "openrouter/auto"},
		{"auto", "custom"},
	}
	for _, tc := range cases {
		note := autoRouteNote(tc.route)
		if !strings.Contains(note, "server-side") || !strings.Contains(note, tc.want) {
			t.Errorf("autoRouteNote(%q) = %q, want server-side note naming %q", tc.route, note, tc.want)
		}
	}
	// Explicit forms must not claim another aggregator did it.
	if note := autoRouteNote("custom/auto"); strings.Contains(note, "or-free") || strings.Contains(note, "openrouter") {
		t.Errorf("autoRouteNote(custom/auto) = %q, want custom only", note)
	}
	if note := autoRouteNote("or-free/auto"); strings.Contains(note, "custom aggregator when") {
		t.Errorf("autoRouteNote(or-free/auto) = %q, want or-free only", note)
	}
	for _, route := range []string{"deepseek/auto", "x/auto", "custom/some-model", ""} {
		if note := autoRouteNote(route); note != "" {
			t.Errorf("autoRouteNote(%q) = %q, want empty", route, note)
		}
	}
}
