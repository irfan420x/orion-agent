package core

// r516 lane A labelfix516: Vega 1a5710ab residual 4 (label).
// sanitizeLabel429 turned trailing politeness into the button
// word ("Log in to your account please now" -> "now") and the
// extraction label cut at every " to " truncated real multiword
// labels ("click Log in to your account" -> "Log in").
// Seam: extractChainSynth409 + sanitizeLabel429 (r441 precedent).

import "testing"

func TestLabelFix516SanitizeTrailingPoliteness(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{"Log in to your account please now", "Log in to your account"},
		{"Log in to your account please", "Log in to your account"},
		{"Sign in with Google please", "Sign in with Google"},
		// Clause captures still reduce to the button word, even
		// with trailing politeness.
		{"ব্রাউজারে orion agent দিয়ে সার্চ দিয়ে Search please", "Search"},
		// Sole-token labels are never emptied.
		{"Please", "Please"},
		{"Now", "Now"},
	} {
		if got := sanitizeLabel429(tc.in); got != tc.want {
			t.Errorf("sanitizeLabel429(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestLabelFix516ExtractToLabels(t *testing.T) {
	for _, tc := range []struct{ name, input, label string }{
		{"log-in-account", "open example.com in the browser, click Log in to your account, tell me the title", "Log in to your account"},
		{"log-in-account-please", "open example.com in the browser, click Log in to your account please, tell me the title", "Log in to your account"},
		{"sign-in-account", "open example.com in the browser, click Sign in to your account, tell me the title", "Sign in to your account"},
		// Innocent purpose clauses still cut at " to ".
		{"search-purpose", "open duckduckgo.com in the browser, click Search to see the results, tell me the title", "Search"},
		{"continue-purpose", "open example.com in the browser, click Continue to checkout, tell me the title", "Continue"},
		// Neighbour multiword label preserved.
		{"sign-in-google", "open example.com in the browser, click Sign in with Google, tell me the title", "Sign in with Google"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := extractChainSynth409(tc.input); got.label != tc.label {
				t.Errorf("extract label = %q (value %q), want %q", got.label, got.value, tc.label)
			}
		})
	}
}
