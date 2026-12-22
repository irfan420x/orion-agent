package core

import (
	"strings"
	"testing"
)

// r864 wxwknd864: a weekend ask armed dayQuery="weekend" with
// the সপ্তাহান্তে label, but weatherDayIndex681 had no weekend
// case, so the Open-Meteo lane fetched forecast_days=1 and
// quoted TODAY's numbers as the weekend forecast. No single
// daily index is "the weekend" — known-place weekend asks take
// the one lean web_search (query already carries "weekend",
// evidence day-class weekend enforced by weather691/699).
func TestWxWknd864WeekendSearchLane(t *testing.T) {
	for _, in := range []string{
		"next weekend dhaka te brishti hobe ki",
		"weekend weather in Dhaka",
		"সপ্তাহান্তে ঢাকার আবহাওয়া কেমন হবে",
	} {
		s := &toolTurnState{}
		if !s.armWeather663(in) {
			t.Fatalf("%q not armed", in)
		}
		if s.wx663.apiURL != "" {
			t.Errorf("%q apiURL=%q, want search lane (no today-as-weekend)", in, s.wx663.apiURL)
		}
		if !strings.Contains(s.wx663.query, "weekend") {
			t.Errorf("%q query=%q, want weekend day", in, s.wx663.query)
		}
		name, args, ok := s.rewriteWeather663("call1")
		if !ok || name != "web_search" || !strings.Contains(args, "weekend") {
			t.Errorf("%q rewrite=%q %q ok=%v, want one lean web_search", in, name, args, ok)
		}
	}
	// Weekend evidence still finals deterministically.
	s := &toolTurnState{}
	if !s.armWeather663("next weekend dhaka te brishti hobe ki") {
		t.Fatal("weekend ask not armed")
	}
	s.recordWeatherOutcome663("web_search", false, false,
		"Dhaka weekend rain chance 40%")
	if !strings.Contains(s.wx663.final, "সপ্তাহান্তে") ||
		!strings.Contains(s.wx663.final, "বৃষ্টির সম্ভাবনা 40%") {
		t.Errorf("weekend final=%q, want সপ্তাহান্তে label + 40%%", s.wx663.final)
	}
	// Non-weekend known-place asks keep the Open-Meteo lane.
	for _, in := range []string{
		"dhaka te aj brishti hobe ki",
		"tomorrow weather in Dhaka",
		"next week dhaka te brishti hobe ki",
	} {
		s := &toolTurnState{}
		if !s.armWeather663(in) {
			t.Fatalf("%q not armed", in)
		}
		if s.wx663.apiURL == "" {
			t.Errorf("%q apiURL empty, want Open-Meteo lane kept", in)
		}
	}
}
