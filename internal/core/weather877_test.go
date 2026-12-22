package core

import (
	"strings"
	"testing"
)

// r877 wxpart877: morning/noon/night weather asks flattened
// to plain today/tomorrow — evening (r670) was the only
// part-of-day class. The part must ride the query and the
// Bengali final label; plain/evening asks stay identical.
func TestWeather877PartOfDay(t *testing.T) {
	parts := map[string][2]string{
		"kal shokale brishti hobe ki":             {"Kaki Bukit, Singapore weather tomorrow morning rain forecast temperature", "আগামীকাল সকালে"},
		"আজ সকালে বৃষ্টি হবে কি?":                 {"Kaki Bukit, Singapore weather today morning rain forecast temperature", "আজ সকালে"},
		"will it rain tomorrow morning in Dhaka?": {"Dhaka weather tomorrow morning rain forecast temperature", "আগামীকাল সকালে"},
		"আজ দুপুরে আবহাওয়া কেমন?":                {"Kaki Bukit, Singapore weather today afternoon rain forecast temperature", "আজ দুপুরে"},
		"aj dupure brishti hobe ki":               {"Kaki Bukit, Singapore weather today afternoon rain forecast temperature", "আজ দুপুরে"},
		"weather in Dhaka this afternoon":         {"Dhaka weather today afternoon rain forecast temperature", "আজ দুপুরে"},
		"aj rate brishti hobe ki":                 {"Kaki Bukit, Singapore weather today night rain forecast temperature", "আজ রাতে"},
		"আজ রাতে বৃষ্টি হবে কি?":                  {"Kaki Bukit, Singapore weather today night rain forecast temperature", "আজ রাতে"},
		"will it rain tonight in Dhaka?":          {"Dhaka weather today night rain forecast temperature", "আজ রাতে"},
	}
	for in, want := range parts {
		s := &toolTurnState{}
		if !s.armWeather663(in) {
			t.Fatalf("%q part-of-day ask not armed", in)
		}
		if s.wx663.query != want[0] {
			t.Errorf("%q query=%q want %q", in, s.wx663.query, want[0])
		}
		s.recordWeatherOutcome663("web_search", false, false, "Rain showers 60% chance, 29°C")
		if !strings.Contains(s.wx663.final, want[1]) {
			t.Errorf("%q final=%q want label %q", in, s.wx663.final, want[1])
		}
	}
	// Innocents: plain, greeting, substring and range asks
	// keep the plain day query; evening (r670) unchanged.
	plain := map[string]string{
		"weather in Dhaka tomorrow":                "Dhaka weather tomorrow rain forecast temperature",
		"good morning, weather in Dhaka today?":    "Dhaka weather today rain forecast temperature",
		"accurate weather in Dhaka today?":         "Dhaka weather today rain forecast temperature",
		"kal shokale ar rate brishti hobe ki":      "Kaki Bukit, Singapore weather tomorrow rain forecast temperature",
		"Will it rain in Kaki Bukit this evening?": "Kaki Bukit, Singapore weather today evening rain forecast temperature",
		"aj bikele brishti hobe ki":                "Kaki Bukit, Singapore weather today evening rain forecast temperature",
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
