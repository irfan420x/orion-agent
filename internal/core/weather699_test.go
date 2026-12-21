package core

import (
	"strings"
	"testing"
)

// r699 weather699 (Vega union692 FIX-NEEDED 0520f2a2 residuals
// 1-6 + 8): prep-place all-matches, trailing unknown city,
// digit-prefixed place token, please-comma negation,
// space-grouped impossible percent, next-weekend day boundary,
// asked-named line unknown-city check.
func TestWeather699Guards(t *testing.T) {
	for _, in := range []string{
		"please, no weather",
		"please, no forecast",
		"please, no rain today",
	} {
		s := &toolTurnState{}
		if s.armWeather663(in) {
			t.Errorf("%q false-armed query=%q, want model path", in, s.wx663.query)
		}
	}
	final := func(ask, evidence string) string {
		s := &toolTurnState{}
		if !s.armWeather663(ask) {
			t.Fatalf("%q not armed", ask)
		}
		s.recordWeatherOutcome663("web_search", false, false, evidence)
		return s.wx663.final
	}
	ask := "dhaka te aj brishti hobe ki"
	good := "\nDhaka today 29°C rain chance 40%"
	// Residuals 1, 2, 3, 8: other-city evidence never quoted
	// under Dhaka, asked evidence kept.
	for _, ev := range []string{
		"rain in the morning in paris, chance 70% today",
		"rain chance 70%, paris",
		"rain chance 70% - paris 12°C today",
		"2dhaka today rain chance 70%",
		"Dhaka today rain chance 70% in paris",
	} {
		f := final(ask, ev+good)
		if strings.Contains(f, "70%") || strings.Contains(f, "paris") ||
			strings.Contains(f, "2dhaka") ||
			!strings.Contains(f, "বৃষ্টির সম্ভাবনা 40%") {
			t.Errorf("residual %q quoted or asked evidence lost: %q", ev, f)
		}
	}
	// Residual 5: space-grouped impossible percent stripped
	// whole, summary never reads its 000% tail.
	f := final(ask, "Dhaka today rain chance 1 000%")
	if strings.Contains(f, "1 000%") || strings.Contains(f, "000%") {
		t.Errorf("space-grouped impossible pct quoted: %q", f)
	}
	// Residual 6: next-weekend evidence is not next-week.
	f = final("next week dhaka te brishti hobe ki",
		"Dhaka next weekend rain chance 70%")
	if strings.Contains(f, "70%") || !strings.Contains(f, "পাইনি") {
		t.Errorf("next-weekend evidence quoted as next-week: %q", f)
	}
	f = final("next weekend dhaka te brishti hobe ki",
		"Dhaka weekend rain chance 40%")
	if !strings.Contains(f, "বৃষ্টির সম্ভাবনা 40%") {
		t.Errorf("weekend evidence lost: %q", f)
	}
	// Legit evidence kept (no over-drop): condition lead,
	// gusty winds, Bay of Bengal, humidity+maybe tail,
	// asked-place line with country name.
	for _, tc := range []struct{ ev, want string }{
		{"Rain chance 60% today, high 32°C", "বৃষ্টির সম্ভাবনা 60%"},
		{"Gusty winds today, rain chance 60%", "বৃষ্টির সম্ভাবনা 60%"},
		{"Bay of Bengal depression today, rain chance 60%", "বৃষ্টির সম্ভাবনা 60%"},
		{"Dhaka, Bangladesh today 29°C rain chance 40%", "বৃষ্টির সম্ভাবনা 40%"},
		{"Dhaka today 29°C rain chance 40% expected", "বৃষ্টির সম্ভাবনা 40%"},
	} {
		f := final(ask, tc.ev)
		if !strings.Contains(f, tc.want) {
			t.Errorf("legit %q over-dropped: %q", tc.ev, f)
		}
	}
}
