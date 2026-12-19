package core

import (
	"strings"
	"testing"
)

// r670 weather670 (Vega 8f625cf4 FIX 1 remainder): a weather ask
// with a second leg (reminder) must not arm the single-call
// lane — the cron leg was dropped (golden chain-03). An evening
// ask must search evening, not plain today (golden weather-03).
func TestWeather670ReminderGuardAndEvening(t *testing.T) {
	for _, in := range []string{
		"Check the weather and set a reminder if it rains",
		"remind me if it rains today",
		"set an alarm if there is a thunderstorm tomorrow",
		"brishti hole mone koriye dio, ajker abhawa kemon?",
		"বৃষ্টি হলে মনে করিয়ে দিও, আজ আবহাওয়া কেমন?",
		"আজ বৃষ্টি হলে রিমাইন্ডার দিও",
	} {
		s := &toolTurnState{}
		if s.armWeather663(in) {
			t.Errorf("%q multi-intent armed query=%q, want model path", in, s.wx663.query)
		}
	}
	// Innocents: plain weather asks still arm, incl. a word that
	// merely contains an alarm substring.
	for _, in := range []string{
		"ajker abhawa kemon?",
		"alarming weather in Dhaka today?",
		"will it rain in Chattogram tomorrow?",
	} {
		s := &toolTurnState{}
		if !s.armWeather663(in) {
			t.Errorf("%q plain weather ask not armed", in)
		}
	}
	evening := map[string]string{
		"Will it rain in Kaki Bukit this evening?": "Kaki Bukit, Singapore weather today evening rain forecast temperature",
		"tomorrow evening weather in Dhaka":        "Dhaka weather tomorrow evening rain forecast temperature",
		"আজ বিকেলে বৃষ্টি হবে কি?":                 "Kaki Bukit, Singapore weather today evening rain forecast temperature",
		"aj bikele brishti hobe ki":                "Kaki Bukit, Singapore weather today evening rain forecast temperature",
	}
	for in, want := range evening {
		s := &toolTurnState{}
		if !s.armWeather663(in) {
			t.Fatalf("%q evening ask not armed", in)
		}
		if s.wx663.query != want {
			t.Errorf("%q query=%q want %q", in, s.wx663.query, want)
		}
		s.recordWeatherOutcome663("web_search", false, false, "Rain showers 60% chance, 29°C")
		if !strings.Contains(s.wx663.final, "বিকেলে") {
			t.Errorf("%q final=%q want বিকেলে label", in, s.wx663.final)
		}
	}
	// No evening word: today/tomorrow queries byte-identical.
	s := &toolTurnState{}
	if !s.armWeather663("weather in Dhaka tomorrow") {
		t.Fatal("tomorrow ask not armed")
	}
	if s.wx663.query != "Dhaka weather tomorrow rain forecast temperature" {
		t.Fatalf("tomorrow query changed: %q", s.wx663.query)
	}
}
