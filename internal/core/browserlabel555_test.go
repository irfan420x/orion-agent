package core

// r555 lane A label555: Vega label536 verdict dac34031
// residuals 1-5. keepAuthRemainder536 purpose list base-forms
// only (gerund/adverb heads kept truncated), service keep
// bounded 1 token (google drive), possessive+purpose-verb
// kept, sanitizeLabel429 "Now now" -> "" and "Shop now, now"
// -> "Shop now,". Seam: cutLabelTo516 + sanitizeLabel429 +
// extractChainSynth409 (r516/r524/r536 precedent).

import "testing"

func TestLabel555CutAuthRemainders(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		// Residual 1: gerund/adverb purpose heads cut.
		{"Log in to managing your account", "Log in"},
		{"Log in to viewing your dashboard", "Log in"},
		{"Log in to securely access your account", "Log in"},
		{"Sign up to continue reading", "Sign up"},
		// Residual 2: two-word service keeps both tokens.
		{"Sign in to google drive", "Sign in to google drive"},
		{"Log in to Google Drive", "Log in to Google Drive"},
		// Residual 3: possessive + purpose verb cuts.
		{"Sign up to our continue reading", "Sign up"},
		{"Log in to your continue", "Log in"},
		{"Log in to your managing", "Log in"},
		// Innocents: capitalised -ly service, possessive+noun,
		// lowercase service, bounded keep all preserved.
		{"Log in to Grammarly", "Log in to Grammarly"},
		{"Sign up to our newsletter", "Sign up to our newsletter"},
		{"Log in to facebook", "Log in to facebook"},
		{"Log in to my account settings", "Log in to my account"},
		{"Log in to continue", "Log in"},
		{"Sign up to the newsletter", "Sign up"},
	} {
		if got := cutLabelTo516(tc.in); got != tc.want {
			t.Errorf("cutLabelTo516(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestLabel555SanitizeNowEdges(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		// Residual 4: all-now collapses to one Now, not "".
		{"Now now", "Now"},
		{"now now now", "now"},
		// Residual 5: no punctuation residue after strip.
		{"Shop now, now", "Shop now"},
		// Innocents (r524/r536).
		{"please now", ""},
		{"Buy now", "Buy now"},
		{"Buy now now", "Buy now"},
		{"Apply now please", "Apply now"},
	} {
		if got := sanitizeLabel429(tc.in); got != tc.want {
			t.Errorf("sanitizeLabel429(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestLabel555ExtractLabels(t *testing.T) {
	for _, tc := range []struct{ name, input, label string }{
		{"gerund-purpose", "open example.com in the browser, click Log in to managing your account, tell me the title", "Log in"},
		{"google-drive", "open example.com in the browser, click Sign in to google drive, tell me the title", "Sign in to google drive"},
		{"shop-now-comma", "open example.com in the browser, click Shop now, now, tell me the title", "Shop now"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := extractChainSynth409(tc.input); got.label != tc.label {
				t.Errorf("extract label = %q (value %q), want %q", got.label, got.value, tc.label)
			}
		})
	}
}
