package core

// r518 lane A clickaux518: Vega clickaux445 verdict 12696e6f
// residuals 1-6 (probe-proven, fix-forward). Seam:
// extractChainSynth409 (r445 precedent).

import "testing"

// Residual 1: aux forms outside the r445 set and danda-
// punctuated aux must never become the click label; the
// implied Search leg fires in search context instead.
func TestClickAux518AuxFormsNeverLabel(t *testing.T) {
	for _, tc := range []struct{ name, input, value, label string }{
		{"click-korben", "open duckduckgo.com in the browser, type orion agent in the search box and click করবেন, tell me the title", "orion agent", "Search"},
		{"click-kor", "open duckduckgo.com in the browser, type orion agent in the search box and click কর, tell me the title", "orion agent", "Search"},
		{"click-kholo", "open duckduckgo.com in the browser, type orion agent in the search box and click খোলো, tell me the title", "orion agent", "Search"},
		{"click-bol", "open duckduckgo.com in the browser, type orion agent in the search box and click বল, tell me the title", "orion agent", "Search"},
		{"click-koro-danda", "open duckduckgo.com in the browser, type orion agent in the search box and click করো। tell me the title", "orion agent", "Search"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := extractChainSynth409(tc.input)
			if got.value != tc.value || got.label != tc.label {
				t.Errorf("extract = value %q label %q, want value %q label %q",
					got.value, got.label, tc.value, tc.label)
			}
		})
	}
}

// Residual 2: label-before recovery also for click দাও/বলো —
// the real label before the click wins over invented Search.
func TestClickAux518LabelBeforeRecovery(t *testing.T) {
	for _, tc := range []struct{ name, input, value, label string }{
		{"home-dao", "browser e duckduckgo.com khule search box e orion agent likhe Home button e click দাও, title বলো", "orion agent", "Home"},
		{"home-bolo", "browser e duckduckgo.com khule search box e orion agent likhe Home button e click বলো, title বলো", "orion agent", "Home"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := extractChainSynth409(tc.input)
			if got.value != tc.value || got.label != tc.label {
				t.Errorf("extract = value %q label %q, want value %q label %q",
					got.value, got.label, tc.value, tc.label)
			}
		})
	}
}

// Residuals 3+4 (slice-caused by r445): an explicitly quoted
// aux-led value/label is owner-specified literal text, never
// instruction — preserved verbatim, never truncated to the
// non-aux tail and never cleared into a wrong recovery.
func TestClickAux518QuotedAuxLiteralPreserved(t *testing.T) {
	for _, tc := range []struct{ name, input, value, label string }{
		{"quoted-value-kore", `open duckduckgo.com in the browser, type "করে দেখুন" in the search box and click Search, tell me the title`, "করে দেখুন", "Search"},
		{"quoted-value-khule", `open duckduckgo.com in the browser, type "খুলে যাও" in the search box and click Search, tell me the title`, "খুলে যাও", "Search"},
		{"quoted-label-khulun", `open example.com in the browser and click "খুলুন", tell me the title`, "", "খুলুন"},
		{"quoted-label-kore", `open example.com in the browser and click "করে দেখুন", tell me the title`, "", "করে দেখুন"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := extractChainSynth409(tc.input)
			if got.value != tc.value || got.label != tc.label {
				t.Errorf("extract = value %q label %q, want value %q label %q",
					got.value, got.label, tc.value, tc.label)
			}
		})
	}
}

// Residual 5: সার্চ converts to Search only with real search
// context; on example.com the literal label is untouched.
func TestClickAux518SearchLabelContext(t *testing.T) {
	for _, tc := range []struct{ name, input, value, label string }{
		{"search-off-ddg", "open example.com in the browser and click সার্চ, tell me the title", "", "সার্চ"},
		{"search-on-ddg", "ব্রাউজারে duckduckgo.com খুলে সার্চ বক্সে orion agent লিখে সার্চ বাটনে click করো, টাইটেল বলো", "orion agent", "Search"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := extractChainSynth409(tc.input)
			if got.value != tc.value || got.label != tc.label {
				t.Errorf("extract = value %q label %q, want value %q label %q",
					got.value, got.label, tc.value, tc.label)
			}
		})
	}
}

// Residual 6: explicit button marker exempts box/type from
// the clause-reduction reject set; unmarked clause landings
// stay rejected.
func TestClickAux518ButtonMarkedLabel(t *testing.T) {
	for _, tc := range []struct{ name, input, value, label string }{
		{"box-button", "browser e example.com khule Box button e click করো, title বলো", "", "Box"},
		{"type-button", "browser e example.com khule Type button e click করো, title বলো", "", "Type"},
		{"plain-click-box", "open example.com in the browser and click Box, tell me the title", "", "Box"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := extractChainSynth409(tc.input)
			if got.value != tc.value || got.label != tc.label {
				t.Errorf("extract = value %q label %q, want value %q label %q",
					got.value, got.label, tc.value, tc.label)
			}
		})
	}
}

// Innocent paths preserved: aux-only click synthesizes
// nothing, no Search invented outside search context, secret
// still refused even quoted, real labels untouched.
func TestClickAux518InnocentPreserved(t *testing.T) {
	for _, tc := range []struct{ name, input, value, label string }{
		{"aux-only-korben", "open duckduckgo.com in the browser and click করবেন, tell me the title", "", ""},
		{"aux-no-search-context", "open example.com in the browser, type hello world and click করবেন, tell me the title", "hello world", ""},
		{"quoted-secret", `open example.com in the browser, type "my password" and click করো`, "", ""},
		{"click-home", "open example.com in the browser and click Home, tell me the title", "", "Home"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := extractChainSynth409(tc.input)
			if got.value != tc.value || got.label != tc.label {
				t.Errorf("extract = value %q label %q, want value %q label %q",
					got.value, got.label, tc.value, tc.label)
			}
		})
	}
}
