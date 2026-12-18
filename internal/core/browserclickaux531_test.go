package core

// r531 lane A clickaux531: Vega clickaux518 verdict 3178762b
// residuals 1-6 (probe-proven, fix-forward). Seam:
// extractChainSynth409 (r445/r518 precedent).

import "testing"

// Residual 1: label-before recovery for the full auxiliary
// family after click (বলুন/করবেন/...), not only দাও/বলো —
// the real label wins over invented Search.
func TestClickAux531LabelBeforeAuxFamily(t *testing.T) {
	for _, tc := range []struct{ name, input, value, label string }{
		{"home-bolun", "browser e duckduckgo.com khule search box e orion agent likhe Home button e click বলুন, title বলো", "orion agent", "Home"},
		{"home-korben", "browser e duckduckgo.com khule search box e orion agent likhe Home button e click করবেন, title বলো", "orion agent", "Home"},
		{"home-kholo", "browser e duckduckgo.com khule search box e orion agent likhe Home button e click খোলো, title বলো", "orion agent", "Home"},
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

// Residual 2: Bengali button noun after a value verb is noun
// use ("Type বাটনে click করো" — Type is the button name),
// never type intent that kills the click-only label.
func TestClickAux531BengaliButtonNoun(t *testing.T) {
	for _, tc := range []struct{ name, input, value, label string }{
		{"type-batone", "browser e example.com khule Type বাটনে click করো, title বলো", "", "Type"},
		{"box-batone", "browser e example.com khule Box বাটনে click করো, title বলো", "", "Box"},
		{"enter-batone", "browser e example.com khule Enter বাটনে click করো, title বলো", "", "Enter"},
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

// Residuals 3+5: label after ক্লিক/press/click is the literal
// button text (সার্চ/টাইপ), never clause garbage ("and") and
// never dropped as type intent outside search context.
func TestClickAux531LiteralSearchTypeLabel(t *testing.T) {
	for _, tc := range []struct{ name, input, value, label string }{
		{"klik-search", "open example.com in the browser and ক্লিক সার্চ, tell me the title", "", "সার্চ"},
		{"press-search", "open example.com in the browser and press সার্চ, tell me the title", "", "সার্চ"},
		{"click-type", "open example.com in the browser and click টাইপ, tell me the title", "", "টাইপ"},
		{"press-type", "open example.com in the browser and press টাইপ, tell me the title", "", "টাইপ"},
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

// Residual 4: noun-সার্চ ("সার্চ বাটনে click করো") is the
// click label, never a value-first verb inventing a value
// from the site prefix; with a typed value on DDG the Search
// leg still fires.
func TestClickAux531SearchButtonNoInventedValue(t *testing.T) {
	for _, tc := range []struct{ name, input, value, label string }{
		{"search-button-example", "browser e example.com khule সার্চ বাটনে click করো, title বলো", "", "সার্চ"},
		{"search-button-ddg", "ব্রাউজারে duckduckgo.com খুলে সার্চ বক্সে orion agent লিখে সার্চ বাটনে click করো, টাইটেল বলো", "orion agent", "Search"},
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

// Residual 6: enter-class value verbs before button are noun
// use (label survives click-only), and the field-e clause
// separator keeps the likhe value clean.
func TestClickAux531EnterButtonAndFieldValue(t *testing.T) {
	for _, tc := range []struct{ name, input, value, label string }{
		{"enter-button", "browser e example.com khule enter button e click করো, title বলো", "", "enter"},
		{"field-e-likhe", "browser e duckduckgo.com khule search field e hello likhe Search click kore title bolo", "hello", "Search"},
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

// Innocent paths preserved: real typing, value-first সার্চ
// করো search, aux-only, quoted secret, real labels.
func TestClickAux531InnocentPreserved(t *testing.T) {
	for _, tc := range []struct{ name, input, value, label string }{
		{"real-typing", "open duckduckgo.com in the browser, type orion agent in the search box and click Search, tell me the title", "orion agent", "Search"},
		{"enter-value", "open duckduckgo.com in the browser, enter orion agent and click Search, tell me the title", "orion agent", "Search"},
		{"value-first-search", "ব্রাউজারে duckduckgo.com খুলে orion agent সার্চ করো, টাইটেল বলো", "orion agent", "Search"},
		{"aux-only", "open duckduckgo.com in the browser and click বলুন, tell me the title", "", ""},
		{"quoted-secret", `open example.com in the browser, type "my password" and click করো`, "", ""},
		{"click-home", "open example.com in the browser and click Home, tell me the title", "", "Home"},
		{"label-before-klik", "ব্রাউজারে example.com খুলে সার্চ বাটনে ক্লিক করো, টাইটেল বলো", "", "সার্চ"},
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
