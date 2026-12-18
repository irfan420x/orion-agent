package core

// r524 lane A label524: Vega labelfix516 verdict 52486ebd
// residuals 1-4. sanitizeLabel429 stripped "now" unconditionally,
// truncating real CTA labels ("Buy now" -> "Buy"); all-politeness
// "please now" reduced to "please". cutLabelTo516 kept auth labels
// too broadly (the/a/an + any noun, second purpose "to" never cut)
// yet too narrowly ("our"/proper-noun remainders and out/off heads
// truncated). Seam: extractChainSynth409 + sanitizeLabel429 +
// cutLabelTo516 (r441/r516 precedent).

import "testing"

func TestLabel524SanitizeNowCTA(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		// Residual 1: "now" is part of a short CTA label.
		{"Buy now", "Buy now"},
		{"Apply now please", "Apply now"},
		{"Shop now", "Shop now"},
		{"Get started now", "Get started now"},
		// Instruction-shaped "now" still strips (r516 innocents).
		{"Log in to your account please now", "Log in to your account"},
		{"Log in to your account now", "Log in to your account"},
		{"Sign in with Google please", "Sign in with Google"},
		// Clause captures still reduce to the button word.
		{"ব্রাউজারে orion agent দিয়ে সার্চ দিয়ে Search now", "Search"},
		{"ব্রাউজারে orion agent দিয়ে সার্চ দিয়ে Search please now", "Search"},
		// Residual 4: all-politeness is no label at all; a sole
		// token stays (r516 innocent, could be literal).
		{"please now", ""},
		{"now please", ""},
		{"Please", "Please"},
		{"Now", "Now"},
	} {
		if got := sanitizeLabel429(tc.in); got != tc.want {
			t.Errorf("sanitizeLabel429(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestLabel524ExtractAuthToLabels(t *testing.T) {
	for _, tc := range []struct{ name, input, label string }{
		{"buy-now", "open example.com in the browser, click Buy now, tell me the title", "Buy now"},
		{"apply-now-please", "open example.com in the browser, click Apply now please, tell me the title", "Apply now"},
		// Residual 2: the/a/an remainders are purpose/destination
		// clauses, not label text.
		{"signup-newsletter", "open example.com in the browser, click Sign up to the newsletter, tell me the title", "Sign up"},
		{"login-site", "open example.com in the browser, click Log in to the site, tell me the title", "Log in"},
		// Residual 2: a later purpose "to" cuts even after a keep.
		{"login-account-continue", "open example.com in the browser, click Log in to your account to continue, tell me the title", "Log in to your account"},
		// Residual 3: proper-noun and "our" remainders keep whole.
		{"login-facebook", "open example.com in the browser, click Log in to Facebook, tell me the title", "Log in to Facebook"},
		{"login-our-account", "open example.com in the browser, click Log in to our account, tell me the title", "Log in to our account"},
		// Innocents (r516).
		{"login-your-account", "open example.com in the browser, click Log in to your account, tell me the title", "Log in to your account"},
		{"search-purpose", "open duckduckgo.com in the browser, click Search to see the results, tell me the title", "Search"},
		{"continue-purpose", "open example.com in the browser, click Continue to checkout, tell me the title", "Continue"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := extractChainSynth409(tc.input); got.label != tc.label {
				t.Errorf("extract label = %q (value %q), want %q", got.label, got.value, tc.label)
			}
		})
	}
}

func TestLabel524CutOutOffHeads(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{"Log out to your account", "Log out to your account"},
		{"Sign out to your dashboard", "Sign out to your dashboard"},
		{"Log off to our workspace", "Log off to our workspace"},
		{"Sign off to the site", "Sign off"},
	} {
		if got := cutLabelTo516(tc.in); got != tc.want {
			t.Errorf("cutLabelTo516(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}
