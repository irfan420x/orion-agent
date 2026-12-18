package core

// r556 lane A clickaux556: Vega clickaux531 verdict 9a603c58
// residuals 1,2,3,4,6 (probe-proven, fix-forward). Seam:
// extractChainSynth409 (r445/r518/r531 precedent).

import "testing"

// Residual 1: Bengali field/box noun after a label word is a
// marker like বাটনে ("Type ফিল্ডে/বক্সে click করো" — Type is
// the label), never the label itself or a reject.
func TestClickAux556BengaliFieldBoxMarker(t *testing.T) {
	for _, tc := range []struct{ name, input, value, label string }{
		{"type-field", "browser e example.com khule Type ফিল্ডে click করো, title বলো", "", "Type"},
		{"type-box", "browser e example.com khule Type বক্সে click করো, title বলো", "", "Type"},
		{"home-field", "browser e example.com khule Home ফিল্ডে click করো, title বলো", "", "Home"},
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

// Residual 2: টাইপ বাটনে is the literal label with or without
// a leading press verb; the press capture must not keep the
// marker+click+aux tail as garbage.
func TestClickAux556TypeButtonLiteral(t *testing.T) {
	for _, tc := range []struct{ name, input, value, label string }{
		{"plain", "browser e example.com khule টাইপ বাটনে click করো, title বলো", "", "টাইপ"},
		{"press", "browser e example.com khule press টাইপ বাটনে click করো, title বলো", "", "টাইপ"},
		{"press-search", "browser e example.com khule press সার্চ বাটনে click করো, title বলো", "", "সার্চ"},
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

// Residual 3: label after ক্লিক is multiword ("ক্লিক Sign
// in"), bounded by aux/title/comma, not first-field only.
func TestClickAux556KlikMultiwordLabel(t *testing.T) {
	for _, tc := range []struct{ name, input, value, label string }{
		{"sign-in", "open example.com in the browser and ক্লিক Sign in, tell me the title", "", "Sign in"},
		{"sign-in-google", "open example.com in the browser and ক্লিক Sign in with Google, tell me the title", "", "Sign in with Google"},
		{"klik-search-koro", "open example.com in the browser and ক্লিক সার্চ করো, tell me the title", "", "সার্চ"},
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

// Residual 4: দিন/khulo are the same auxiliary family after
// click; label-before recovery wins, aux alone is no label.
func TestClickAux556DinKhuloAux(t *testing.T) {
	for _, tc := range []struct{ name, input, value, label string }{
		{"home-din", "browser e duckduckgo.com khule search box e orion agent likhe Home button e click দিন, title বলো", "orion agent", "Home"},
		{"home-khulo", "browser e duckduckgo.com khule search box e orion agent likhe Home button e click khulo, title বলো", "orion agent", "Home"},
		{"din-only", "open example.com in the browser and click দিন, tell me the title", "", ""},
		{"khulo-only", "open example.com in the browser and click khulo, tell me the title", "", ""},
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

// Residual 6: noun-সার্চ before বক্সে invents no value from
// the site prefix (বাটনে precedent, r531 residual 4).
func TestClickAux556SearchBoxNoInventedValue(t *testing.T) {
	for _, tc := range []struct{ name, input, value, label string }{
		{"search-box-example", "browser e example.com khule সার্চ বক্সে click করো, title বলো", "", "Search"},
		{"type-box-example", "browser e example.com khule টাইপ বক্সে click করো, title বলো", "", "টাইপ"},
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

// Innocent paths preserved: real typing, quoted aux literal,
// label-before ক্লিক, aux-only, real multiword label.
func TestClickAux556InnocentPreserved(t *testing.T) {
	for _, tc := range []struct{ name, input, value, label string }{
		{"real-typing", "open duckduckgo.com in the browser, type orion agent in the search box and click Search, tell me the title", "orion agent", "Search"},
		{"quoted-din", `open example.com in the browser and click "দিন", tell me the title`, "", "দিন"},
		{"label-before-klik", "ব্রাউজারে example.com খুলে সার্চ বাটনে ক্লিক করো, টাইটেল বলো", "", "সার্চ"},
		{"aux-only", "open duckduckgo.com in the browser and click বলুন, tell me the title", "", ""},
		{"click-sign-in", "open example.com in the browser and click Sign in, tell me the title", "", "Sign in"},
		{"search-box-typing", "ব্রাউজারে duckduckgo.com খুলে সার্চ বক্সে orion agent লিখে সার্চ বাটনে click করো, টাইটেল বলো", "orion agent", "Search"},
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
