package core

import (
	"strings"
	"testing"
)

// r888 wxmonth888: bare-month weather asks (wxdate879
// residual) flattened to today — "december e dhaka te
// brishti hobe ki" queried "... weather today ...", took
// the Open-Meteo daily index 0 for a known place, and
// quoted today evidence under the আজ label. A marked bare
// month is its own day class (date/weekday pattern): it
// rides the lean search query and the Bengali label, no
// API index-0 numbers, evidence naming today/another
// month drops. Unmarked month words (modal "may"),
// invalid dates and plain asks keep today's path.
func TestWeather888BareMonth(t *testing.T) {
	month := map[string][3]string{
		"december e dhaka te brishti hobe ki":        {"Dhaka weather december rain forecast temperature", "ডিসেম্বরে", "december"},
		"january mashe singapore weather kemon hobe": {"Singapore weather january rain forecast temperature", "জানুয়ারিতে", "january"},
		"ডিসেম্বরে ঢাকায় বৃষ্টি হবে কি?":            {"ঢাকা weather december rain forecast temperature", "ডিসেম্বরে", "december"},
		"weather in dhaka in january":                {"Dhaka weather january rain forecast temperature", "জানুয়ারিতে", "january"},
		"december month e dhaka weather":             {"Dhaka weather december rain forecast temperature", "ডিসেম্বরে", "december"},
	}
	for in, want := range month {
		s := &toolTurnState{}
		if !s.armWeather663(in) {
			t.Fatalf("%q bare-month ask not armed", in)
		}
		if s.wx663.query != want[0] {
			t.Errorf("%q query=%q want %q", in, s.wx663.query, want[0])
		}
		if s.wx663.apiURL != "" {
			t.Errorf("%q apiURL=%q want search lane (no index-0 numbers)", in, s.wx663.apiURL)
		}
		s.recordWeatherOutcome663("web_search", false, false,
			"today rain chance 90%, 31°C\nin "+want[2]+" rain chance 40%, 29°C")
		if !strings.Contains(s.wx663.final, want[1]) {
			t.Errorf("%q final=%q want label %q", in, s.wx663.final, want[1])
		}
		if strings.Contains(s.wx663.final, "90%") {
			t.Errorf("%q final=%q quoted today evidence for a bare-month ask", in, s.wx663.final)
		}
		if !strings.Contains(s.wx663.final, "40%") {
			t.Errorf("%q final=%q dropped bare-month evidence", in, s.wx663.final)
		}
	}
	// Innocents keep today's query byte-identical: modal
	// may, invalid dates (no locative marker), plain ask.
	plain := map[string]string{
		"may i know the weather in dhaka":      "Dhaka weather today rain forecast temperature",
		"32 december dhaka te brishti hobe ki": "Dhaka weather today rain forecast temperature",
		"30 february dhaka weather":            "Dhaka weather today rain forecast temperature",
		"weather in Dhaka today":               "Dhaka weather today rain forecast temperature",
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
	// More specific classes still win over a bare month.
	specific := map[string]string{
		"25 december dhaka te brishti hobe ki": "Dhaka weather 25 december rain forecast temperature",
		"friday december e dhaka weather":      "Dhaka weather friday rain forecast temperature",
	}
	for in, want := range specific {
		s := &toolTurnState{}
		if !s.armWeather663(in) {
			t.Fatalf("%q ask not armed", in)
		}
		if s.wx663.query != want {
			t.Errorf("%q query=%q want %q", in, s.wx663.query, want)
		}
	}
}
