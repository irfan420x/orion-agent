package core

import (
	"strings"
	"testing"
)

// r879 wxdate879: explicit calendar-date weather asks
// flattened to today — "25 december dhaka te brishti
// hobe?" queried "... weather today ...", took the
// Open-Meteo daily index 0 for a known place, and quoted
// today evidence under a plain label. The date is its own
// day class (weekday876 pattern): it rides the lean search
// query and the Bengali label, no API index-0 numbers,
// evidence naming today/another date drops.
func TestWeather879ExplicitDate(t *testing.T) {
	dated := map[string][3]string{
		"25 december dhaka te brishti hobe ki": {"Dhaka weather 25 december rain forecast temperature", "২৫ ডিসেম্বরে", "25 december"},
		"weather in Dhaka on December 25":      {"Dhaka weather 25 december rain forecast temperature", "২৫ ডিসেম্বরে", "25 december"},
		"২৫ ডিসেম্বর ঢাকায় বৃষ্টি হবে কি?":           {"ঢাকা weather 25 december rain forecast temperature", "২৫ ডিসেম্বরে", "25 december"},
		"january 1st singapore weather kemon hobe":    {"Singapore weather 1 january rain forecast temperature", "১ জানুয়ারিতে", "1 january"},
		"december er 25 tarikh dhaka te brishti hobe": {"Dhaka weather 25 december rain forecast temperature", "২৫ ডিসেম্বরে", "25 december"},
	}
	for in, want := range dated {
		s := &toolTurnState{}
		if !s.armWeather663(in) {
			t.Fatalf("%q dated ask not armed", in)
		}
		if s.wx663.query != want[0] {
			t.Errorf("%q query=%q want %q", in, s.wx663.query, want[0])
		}
		if s.wx663.apiURL != "" {
			t.Errorf("%q apiURL=%q want search lane (no index-0 numbers)", in, s.wx663.apiURL)
		}
		s.recordWeatherOutcome663("web_search", false, false,
			"today rain chance 90%, 31°C\n"+want[2]+" rain chance 40%, 29°C")
		if !strings.Contains(s.wx663.final, want[1]) {
			t.Errorf("%q final=%q want label %q", in, s.wx663.final, want[1])
		}
		if strings.Contains(s.wx663.final, "90%") {
			t.Errorf("%q final=%q quoted today evidence for a dated ask", in, s.wx663.final)
		}
	}
	// Innocents: plain, invalid-date and bare-month asks
	// keep today's query byte-identical.
	plain := map[string]string{
		"weather in Dhaka today":               "Dhaka weather today rain forecast temperature",
		"32 december dhaka te brishti hobe ki": "Dhaka weather today rain forecast temperature",
		"30 february dhaka weather":            "Dhaka weather today rain forecast temperature",
		"december e dhaka te brishti hobe ki":  "Dhaka weather today rain forecast temperature",
	}
	for in, want := range plain {
		s := &toolTurnState{}
		if !s.armWeather663(in) {
			t.Fatalf("%q ask not armed", in)
		}
		if s.wx663.query != want {
			t.Errorf("%q query=%q want %q", in, s.wx663.query, want)
		}
	}
}
