package core

import (
	"strings"
	"testing"
)

// r691 weather691 (Vega weather679 FIX-NEEDED 5ff25802):
// unknown-city mid-line/lowercase, next-week/parshu day
// mismatch, please-no negation, digit-boundary place,
// comma-grouped impossible percent. weather681 golden FIX
// (d32ba0a9) already closed by weather689 on main.
func TestWeather691Guards(t *testing.T) {
	for _, in := range []string{
		"please no weather",
		"please no forecast",
		"no weather, please",
	} {
		s := &toolTurnState{}
		if s.armWeather663(in) {
			t.Errorf("%q false-armed query=%q, want model path", in, s.wx663.query)
		}
	}
	if got := weatherLocation663("weather in dhaka2"); got == "Dhaka" {
		t.Errorf("dhaka2 substring-matched Dhaka, want generic place")
	}
	if got := weatherLocation663("weather in dhaka today"); got != "Dhaka" {
		t.Errorf("dhaka location=%q want Dhaka", got)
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
	// Unknown other city: mid-line capital, lowercase lead,
	// prep-place, day-adjacent lowercase — never quoted.
	for _, ev := range []string{
		"today in Paris 12°C rain 70%",
		"paris today 12°C rain 70%",
		"rain over London today, chance 70%",
		"today paris 12°C rain chance 70%",
		"dhaka2 today 29°C rain chance 70%",
	} {
		f := final(ask, ev+good)
		if strings.Contains(f, "70%") || strings.Contains(f, "Paris") ||
			strings.Contains(f, "paris") || strings.Contains(f, "London") ||
			!strings.Contains(f, "বৃষ্টির সম্ভাবনা 40%") {
			t.Errorf("unknown-city %q quoted or asked evidence lost: %q", ev, f)
		}
	}
	// Legit no-city evidence still quoted (no over-drop).
	f := final(ask, "Rain chance 60% today, high 32°C")
	if !strings.Contains(f, "বৃষ্টির সম্ভাবনা 60%") {
		t.Errorf("no-city rain evidence over-dropped: %q", f)
	}
	f = final(ask, "Partly cloudy today, temperature 31°C, rain chance 20%")
	if !strings.Contains(f, "বৃষ্টির সম্ভাবনা 20%") {
		t.Errorf("condition-lead evidence over-dropped: %q", f)
	}
	// Day class exact: other-day-only evidence never quoted.
	for _, tc := range []struct{ ask, ev string }{
		{ask, "Dhaka next week rain chance 70%"},
		{ask, "Dhaka parshu rain chance 70%"},
		{ask, "Dhaka পরশু বৃষ্টির সম্ভাবনা 70%"},
		{ask, "Dhaka day after tomorrow rain chance 70%"},
		{"next week dhaka te brishti hobe ki", "Dhaka tomorrow rain chance 70%"},
		{"next week dhaka te brishti hobe ki", "Dhaka today rain chance 70%"},
		{"parshu dhaka te brishti hobe ki", "Dhaka tomorrow rain chance 70%"},
		{"kalke dhaka te brishti hobe ki", "Dhaka next week rain chance 70%"},
	} {
		f := final(tc.ask, tc.ev)
		if strings.Contains(f, "70%") || !strings.Contains(f, "পাইনি") {
			t.Errorf("day mismatch ask=%q ev=%q quoted: %q", tc.ask, tc.ev, f)
		}
	}
	// Asked-day evidence kept for parshu / next week.
	f = final("parshu dhaka te brishti hobe ki", "Dhaka day after tomorrow rain chance 40%")
	if !strings.Contains(f, "বৃষ্টির সম্ভাবনা 40%") {
		t.Errorf("parshu evidence lost: %q", f)
	}
	f = final("next week dhaka te brishti hobe ki", "Dhaka next week rain chance 40%")
	if !strings.Contains(f, "বৃষ্টির সম্ভাবনা 40%") {
		t.Errorf("next-week evidence lost: %q", f)
	}
	// Comma-grouped impossible percent never quoted verbatim.
	f = final(ask, "Dhaka today 29°C rain chance 1,000%")
	if strings.Contains(f, "1,000%") || strings.Contains(f, "000%") {
		t.Errorf("comma-grouped impossible pct quoted: %q", f)
	}
}
