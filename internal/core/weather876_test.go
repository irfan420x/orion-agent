package core

import (
	"strings"
	"testing"
)

// r876 wxweekday876: a named-weekday weather ask armed the
// deterministic lane but was flattened to today — Open-Meteo
// daily index 0 quoted with no weekday label, fallback query
// said "today", and Friday evidence quoted as today's (and
// today's under Friday). Same wrong-day class as wxwknd864.
// A weekday has no single daily index without date math, so
// like weekend it takes the one lean search lane with the
// weekday in the query, label and evidence day class.
func TestWeather876WeekdayNotToday(t *testing.T) {
	arm := func(ask string) *toolTurnState {
		s := &toolTurnState{}
		if !s.armWeather663(ask) {
			t.Fatalf("%q not armed", ask)
		}
		return s
	}
	for _, ask := range []string{
		"friday te dhaka te brishti hobe ki",
		"shukrobar dhaka te brishti hobe ki",
		"শুক্রবার ঢাকার আবহাওয়া কেমন",
		"weather in Dhaka on Friday",
	} {
		s := arm(ask)
		if !strings.Contains(s.wx663.query, "friday") {
			t.Errorf("ask=%q query=%q, want friday in query", ask, s.wx663.query)
		}
		if s.wx663.apiURL != "" {
			t.Errorf("ask=%q apiURL=%q, want search lane (no daily index is Friday)",
				ask, s.wx663.apiURL)
		}
	}
	// Friday ask: Friday evidence answers under the Friday
	// label; today's line never rides along.
	s := arm("friday te dhaka te brishti hobe ki")
	s.recordWeatherOutcome663("web_search", false, false,
		"Dhaka today 29°C rain chance 20%\n"+
			"Dhaka friday 30°C rain chance 70%")
	if f := s.wx663.final; !strings.Contains(f, "শুক্রবারে") ||
		!strings.Contains(f, "বৃষ্টির সম্ভাবনা 70%") ||
		strings.Contains(f, "20%") {
		t.Errorf("friday final=%q, want শুক্রবারে label + 70%%, no 20%%", f)
	}
	// Today ask: Friday-only evidence is honest no-info,
	// never Friday's number stated as today's.
	s = arm("dhaka te aj brishti hobe ki")
	s.recordWeatherOutcome663("web_search", false, false,
		"Dhaka friday 30°C rain chance 70%")
	if f := s.wx663.final; strings.Contains(f, "70%") ||
		!strings.Contains(f, "পাইনি") {
		t.Errorf("today final from friday evidence=%q, want honest no-info", f)
	}
	// Controls: tomorrow known-place keeps the API lane;
	// a Friday song ask never arms weather.
	if s := arm("kalke dhaka te brishti hobe ki"); s.wx663.apiURL == "" {
		t.Errorf("tomorrow ask lost API lane: query=%q", s.wx663.query)
	}
	if weatherIntent663("friday te gan chalao") {
		t.Errorf("friday song ask armed weather")
	}
}
