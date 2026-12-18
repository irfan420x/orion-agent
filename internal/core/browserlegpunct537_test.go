package core

import "testing"

// r537 legpunct537: Vega legmatch527 verdict 933df950 residual 2 —
// a punctuation-only extracted leg ("!!!") normalized to empty and
// was conflated with no-extracted-leg legacy counting, so any
// content completed the leg (fail-open). It must count only on an
// exact raw match; a truly empty extracted leg keeps legacy
// counting, and normal legs are unchanged.
func TestLegPunct537PunctuationOnlyExtractedLeg(t *testing.T) {
	cases := []struct {
		content, extracted string
		want               bool
	}{
		// Punctuation-only extracted: wrong content never counts.
		{"hello", "!!!", false},
		{"Search", "!!!", false},
		{"?", "!!!", false},
		{"!!", "!!!", false},
		{"!!!!", "!!!", false},
		{"...", "!!!", false},
		// Exact raw punctuation match counts (trimmed).
		{"!!!", "!!!", true},
		{"  !!!  ", "!!!", true},
		{"!!!", "  !!!", true},
		{"...", "...", true},
		// Truly empty extracted keeps legacy non-empty counting.
		{"hello", "", true},
		{"hello", "   ", true},
		{"", "", false},
		{"!!!", "", false},
		// Normal legs unchanged.
		{"orion-agent", "orion agent", true},
		{"agent", "orion agent", false},
		{"Search", "Search now", true},
		{"!!!", "Search", false},
	}
	for _, tc := range cases {
		if got := legContentMatches521(tc.content, tc.extracted); got != tc.want {
			t.Errorf("legContentMatches521(%q, %q) = %v, want %v", tc.content, tc.extracted, got, tc.want)
		}
	}
}
