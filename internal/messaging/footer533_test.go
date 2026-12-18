package messaging

import (
	"strings"
	"testing"

	"github.com/irfan/orion/internal/core"
)

// footer533 (Vega hcnauto523 4fd465c2 residual 1): the custom
// serving-model footer list is bounded and sanitised — at most
// 3 distinct models named with a "+N more" remainder, case
// variants deduped keeping the first-served form, control
// runes (incl. newline) stripped from provider-reported names,
// per-name rune cap. Innocents: <=3 models, single, configured
// auto, bare custom and normal providers unchanged.
func TestFormatFooterCustomBounded533(t *testing.T) {
	turn := &core.TurnStats{
		Provider: "custom",
		Model:    "auto",
		ServingModels: []string{
			"vendor/a", "vendor/b", "vendor/c", "vendor/d", "vendor/e",
		},
		Tokens: 100,
	}
	if got, want := FormatFooter(turn), "— 100 tokens · custom/vendor/a+vendor/b+vendor/c+2 more"; got != want {
		t.Errorf("FormatFooter(5 models) = %q, want %q", got, want)
	}
	// Exactly 3 stays byte-identical to hcnauto523.
	turn3 := &core.TurnStats{
		Provider:      "custom",
		Model:         "auto",
		ServingModels: []string{"vendor/a", "vendor/b", "vendor/c"},
		Tokens:        100,
	}
	if got, want := FormatFooter(turn3), "— 100 tokens · custom/vendor/a+vendor/b+vendor/c"; got != want {
		t.Errorf("FormatFooter(3 models) = %q, want %q", got, want)
	}
	// 4 models: remainder is 1.
	turn4 := &core.TurnStats{
		Provider:      "custom",
		Model:         "auto",
		ServingModels: []string{"vendor/a", "vendor/b", "vendor/c", "vendor/d"},
		Tokens:        100,
	}
	if got, want := FormatFooter(turn4), "— 100 tokens · custom/vendor/a+vendor/b+vendor/c+1 more"; got != want {
		t.Errorf("FormatFooter(4 models) = %q, want %q", got, want)
	}
}

func TestFormatFooterCustomCaseDedupe533(t *testing.T) {
	turn := &core.TurnStats{
		Provider:      "custom",
		Model:         "auto",
		ServingModels: []string{"Vendor/A", "vendor/a", "VENDOR/A", "vendor/b"},
		Tokens:        10,
	}
	if got, want := FormatFooter(turn), "— 10 tokens · custom/Vendor/A+vendor/b"; got != want {
		t.Errorf("FormatFooter(case dedupe) = %q, want %q", got, want)
	}
}

func TestFormatFooterCustomSanitised533(t *testing.T) {
	turn := &core.TurnStats{
		Provider:      "custom",
		Model:         "auto",
		ServingModels: []string{"vendor/a\ninjected", "vendor/b\tc", "\x00\x1f"},
		Tokens:        10,
	}
	got := FormatFooter(turn)
	if want := "— 10 tokens · custom/vendor/ainjected+vendor/bc"; got != want {
		t.Errorf("FormatFooter(sanitised) = %q, want %q", got, want)
	}
	if strings.ContainsAny(got, "\n\t\x00\x1f") {
		t.Errorf("FormatFooter(sanitised) contains control rune: %q", got)
	}
	// All serving names sanitise away: fall through to the
	// configured form, never an empty custom/.
	turn2 := &core.TurnStats{
		Provider:      "custom",
		Model:         "auto",
		ServingModels: []string{"\n", " \t "},
		Tokens:        10,
	}
	if got, want := FormatFooter(turn2), "— 10 tokens · custom/auto"; got != want {
		t.Errorf("FormatFooter(all-blank serving) = %q, want %q", got, want)
	}
	// Configured-model branch is sanitised too.
	turn3 := &core.TurnStats{Provider: "custom", Model: "pin\nned", Tokens: 10}
	if got, want := FormatFooter(turn3), "— 10 tokens · custom/pinned"; got != want {
		t.Errorf("FormatFooter(configured sanitised) = %q, want %q", got, want)
	}
	turn4 := &core.TurnStats{Provider: "custom", Model: "\n\t", Tokens: 10}
	if got, want := FormatFooter(turn4), "— 10 tokens · custom"; got != want {
		t.Errorf("FormatFooter(configured blank) = %q, want %q", got, want)
	}
}

func TestFormatFooterCustomNameCap533(t *testing.T) {
	long := "vendor/" + strings.Repeat("x", 80)
	turn := &core.TurnStats{
		Provider:      "custom",
		Model:         "auto",
		ServingModels: []string{long},
		Tokens:        10,
	}
	got := FormatFooter(turn)
	want := "— 10 tokens · custom/vendor/" + strings.Repeat("x", 40) + "…"
	if got != want {
		t.Errorf("FormatFooter(name cap) = %q, want %q", got, want)
	}
	// A name exactly at the cap is untouched.
	exact := "vendor/" + strings.Repeat("y", 41)
	turn2 := &core.TurnStats{
		Provider:      "custom",
		Model:         "auto",
		ServingModels: []string{exact},
		Tokens:        10,
	}
	if got, want := FormatFooter(turn2), "— 10 tokens · custom/"+exact; got != want {
		t.Errorf("FormatFooter(exact cap) = %q, want %q", got, want)
	}
}
