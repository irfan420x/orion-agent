package core

import (
	"strings"
	"testing"
)

// r873 wxmix873: a mixed-day evidence line (asked day AND
// another day on one line) was kept whole and the rain
// summary took the FIRST percent, stating the wrong day's
// number under the asked day's label. Weekend asks always
// take this search lane (r864); unknown places too. The
// mixed line must drop like an other-city line; a separate
// asked-day line still answers.
func TestWeather873MixedDayLineDropped(t *testing.T) {
	final := func(ask, evidence string) string {
		s := &toolTurnState{}
		if !s.armWeather663(ask) {
			t.Fatalf("%q not armed", ask)
		}
		s.recordWeatherOutcome663("web_search", false, false, evidence)
		return s.wx663.final
	}
	for _, tc := range []struct{ ask, ev, want, ban string }{
		// Asked tomorrow, today's percent first on the line.
		{"kalke dhaka te brishti hobe ki",
			"Dhaka today rain chance 20%, tomorrow rain chance 80%\n" +
				"Dhaka tomorrow 30°C rain chance 80%",
			"বৃষ্টির সম্ভাবনা 80%", "20%"},
		// Asked today, tomorrow's percent first.
		{"dhaka te aj brishti hobe ki",
			"Dhaka tomorrow rain chance 80%, today rain chance 20%\n" +
				"Dhaka today 29°C rain chance 20%",
			"বৃষ্টির সম্ভাবনা 20%", "80%"},
		// Asked weekend (search lane by construction),
		// today's percent first.
		{"next weekend dhaka te brishti hobe ki",
			"Dhaka today rain chance 20%, weekend rain chance 70%\n" +
				"Dhaka weekend 30°C rain chance 70%",
			"বৃষ্টির সম্ভাবনা 70%", "20%"},
		// Bengali digits, asked tomorrow.
		{"kalke dhaka te brishti hobe ki",
			"Dhaka আজ বৃষ্টির সম্ভাবনা ২০%, আগামীকাল বৃষ্টির সম্ভাবনা ৮০%\n" +
				"Dhaka tomorrow 30°C rain chance 80%",
			"বৃষ্টির সম্ভাবনা 80%", "২০%"},
	} {
		f := final(tc.ask, tc.ev)
		if !strings.Contains(f, tc.want) || strings.Contains(f, tc.ban) {
			t.Errorf("mixed-day ask=%q final=%q want %q, banned %q",
				tc.ask, f, tc.want, tc.ban)
		}
	}
	// Mixed line alone: honest no-info, never a wrong-day
	// number.
	f := final("kalke dhaka te brishti hobe ki",
		"Dhaka today rain chance 20%, tomorrow rain chance 80%")
	if strings.Contains(f, "20%") || strings.Contains(f, "80%") ||
		!strings.Contains(f, "পাইনি") {
		t.Errorf("mixed-only evidence quoted a percent: %q", f)
	}
}
