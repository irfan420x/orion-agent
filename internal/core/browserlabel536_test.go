package core

// r536 lane A label536: Vega union526 verdict 993486f8 residuals
// 1-5. keepAuthRemainder524 account set singular-only, proper-noun
// capital-only, possessive keep account-noun-only, the/a/an always
// cut, keep unbounded, sanitizeLabel429 double-now survives.
// Seam: extractChainSynth409 + sanitizeLabel429 + cutLabelTo516
// (r441/r516/r524 precedent).

import "testing"

func TestLabel536CutAuthRemainders(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		// Residual 1: plural account-class nouns keep.
		{"Log in to your accounts", "Log in to your accounts"},
		{"Sign in to our profiles", "Sign in to our profiles"},
		{"Log in to this dashboards", "Log in to this dashboards"},
		{"Sign up to your workspaces", "Sign up to your workspaces"},
		// Residual 2: lowercase service/target keeps.
		{"Log in to facebook", "Log in to facebook"},
		{"Sign in to gmail", "Sign in to gmail"},
		{"Log in to facebook account", "Log in to facebook account"},
		{"Log in to Facebook", "Log in to Facebook"},
		// Residual 3: possessive + noun, and the + account-class.
		{"Sign up to our newsletter", "Sign up to our newsletter"},
		{"Log in to the account", "Log in to the account"},
		{"Log in to the accounts", "Log in to the accounts"},
		{"Log in to your facebook account", "Log in to your facebook account"},
		// Residual 4: keep is bounded after the noun phrase.
		{"Log in to my account settings", "Log in to my account"},
		{"Log in to your account settings page", "Log in to your account"},
		{"Sign up to our newsletter today", "Sign up to our newsletter"},
		// Innocents: purpose / non-account determiner still cut.
		{"Log in to continue", "Log in"},
		{"Sign up to see the results", "Sign up"},
		{"Log in to view your account", "Log in"},
		{"Sign up to the newsletter", "Sign up"},
		{"Log in to the site", "Log in"},
		{"Log in to your account to continue", "Log in to your account"},
		{"Continue to checkout", "Continue"},
		{"Search to see the results", "Search"},
	} {
		if got := cutLabelTo516(tc.in); got != tc.want {
			t.Errorf("cutLabelTo516(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestLabel536SanitizeDoubleNow(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		// Residual 5: repeated trailing now collapses.
		{"Buy now now", "Buy now"},
		{"Shop now now please", "Shop now"},
		{"Apply now now now", "Apply now"},
		// Innocents (r524).
		{"Buy now", "Buy now"},
		{"Apply now please", "Apply now"},
		{"Log in to your account please now", "Log in to your account"},
		{"please now", ""},
	} {
		if got := sanitizeLabel429(tc.in); got != tc.want {
			t.Errorf("sanitizeLabel429(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestLabel536ExtractLabels(t *testing.T) {
	for _, tc := range []struct{ name, input, label string }{
		{"accounts", "open example.com in the browser, click Log in to your accounts, tell me the title", "Log in to your accounts"},
		{"facebook-lower", "open example.com in the browser, click Log in to facebook, tell me the title", "Log in to facebook"},
		{"our-newsletter", "open example.com in the browser, click Sign up to our newsletter, tell me the title", "Sign up to our newsletter"},
		{"the-account", "open example.com in the browser, click Log in to the account, tell me the title", "Log in to the account"},
		{"buy-now-now", "open example.com in the browser, click Buy now now, tell me the title", "Buy now"},
		{"purpose-innocent", "open example.com in the browser, click Log in to continue, tell me the title", "Log in"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := extractChainSynth409(tc.input); got.label != tc.label {
				t.Errorf("extract label = %q (value %q), want %q", got.label, got.value, tc.label)
			}
		})
	}
}
