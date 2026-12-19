package core

import (
	"strings"
	"testing"
)

// r666 weather666: tomorrow/kalke asks must search tomorrow, not
// today; past asks must not arm; today asks unchanged.
func TestWeather666DayAware(t *testing.T) {
	for _, in := range []string{
		"will it rain in Chattogram tomorrow?",
		"kalke dhaka te brishti hobe ki",
		"আগামীকাল ঢাকায় বৃষ্টি হবে কি?",
		"tomorrow weather in Singapore",
	} {
		s := &toolTurnState{}
		if !s.armWeather663(in) {
			t.Fatalf("%q not armed", in)
		}
		if !strings.Contains(s.wx663.query, "tomorrow") || strings.Contains(s.wx663.query, "weather today") {
			t.Fatalf("%q query=%q want tomorrow", in, s.wx663.query)
		}
		s.recordWeatherOutcome663("web_search", false, false, "Rain showers 80% chance, 29°C")
		if !strings.Contains(s.wx663.final, "আগামীকাল") {
			t.Fatalf("%q final=%q want আগামীকাল label", in, s.wx663.final)
		}
	}
	for _, in := range []string{
		"gotokal brishti hoisilo ki",
		"গতকাল বৃষ্টি হয়েছিল কি?",
		"did it rain yesterday?",
	} {
		s := &toolTurnState{}
		if s.armWeather663(in) {
			t.Fatalf("%q past ask armed query=%q", in, s.wx663.query)
		}
	}
	s := &toolTurnState{}
	if !s.armWeather663("ajker abhawa kemon?") {
		t.Fatal("today ask not armed")
	}
	if s.wx663.query != "Kaki Bukit, Singapore weather today rain forecast temperature" {
		t.Fatalf("today query changed: %q", s.wx663.query)
	}
	s.recordWeatherOutcome663("web_search", false, false, "Sunny 31°C")
	if strings.Contains(s.wx663.final, "আগামীকাল") {
		t.Fatalf("today final mislabelled: %q", s.wx663.final)
	}
}
