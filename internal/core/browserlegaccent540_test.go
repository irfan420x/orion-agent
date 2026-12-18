package core

import "testing"

// r540 legaccent540: Vega legmatch527 verdict 933df950 residual 5 —
// accent-sensitive matching ("café" != "cafe", fail-closed). A legit
// leg whose extracted label/value carries a Latin diacritic never
// counted when the call content was the plain-ASCII form (or vice
// versa), and precomposed vs decomposed forms also mismatched, so
// the chain never completed on that leg. normLeg521 now folds Latin
// diacritics to base letters and drops combining diacritical marks;
// Bengali/other-script marks are untouched, distinct base letters
// stay distinct, and partial/glued forms still fail closed.
func TestLegAccent540DiacriticFolding(t *testing.T) {
	cases := []struct {
		content, extracted string
		want               bool
	}{
		// Vega probe, both directions.
		{"cafe", "café", true},
		{"café", "cafe", true},
		// Common diacritic labels/values, ASCII content.
		{"resume", "résumé", true},
		{"Zurich", "Zürich", true},
		{"Sao Paulo", "São Paulo", true},
		{"naive", "naïve", true},
		{"Lodz", "Łódź", true},
		{"oeuvre", "œuvre", true},
		{"strasse", "straße", true},
		{"senor", "señor", true},
		{"cafe menu", "café", true},
		{"Sao Paulo", "São Paulo city", true},
		// Decomposed form (e + U+0301) equals precomposed/ASCII.
		{"cafe\u0301", "café", true},
		{"cafe", "cafe\u0301", true},
		// Distinct base letters stay distinct.
		{"cake", "café", false},
		{"cafe", "caffè", false},
		{"resume", "résumer", false},
		// Partial/glued forms still fail closed.
		{"caf", "café", false},
		{"xcafe", "café", false},
		{"cafex", "café", false},
		// Bengali identity and r527/r539 rules unchanged.
		{"খুঁজুন", "খুঁজুন", true},
		{"খুঁজু", "খুঁজুন", false},
		{"xঢাকা", "ঢাকা", false},
		{"ঢাকায়", "ঢাকা", true},
		{"agent", "orion agent", false},
		{"search button", "Search", true},
	}
	for _, tc := range cases {
		if got := legContentMatches521(tc.content, tc.extracted); got != tc.want {
			t.Errorf("legContentMatches521(%q, %q) = %v, want %v",
				tc.content, tc.extracted, got, tc.want)
		}
	}
}
