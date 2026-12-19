package tools

import (
	"testing"
	"time"
)

// dowstar615: a day-of-week field covering every weekday via the
// Sunday alias ("0-6", "1-7", full lists) is unrestricted, exactly
// like "*". cronstar614 checked coverage over bounds 0-7, so those
// masks (missing bit 7 / bit 0) kept dowStar=false and dayMatches
// OR semantics let the every-day dow swallow the restricted dom:
// "0 9 15 * 0-6" fired daily instead of on the 15th.
// 2026-11-15 is a Sunday, 2026-11-16 a Monday.
func TestDowStar615FullWeekAliasIsUnrestricted(t *testing.T) {
	cases := []struct {
		expr  string
		after string
		want  string
	}{
		// Full-week dow spellings: dom (15th) decides.
		{"0 9 15 * 0-6", "2026-11-16T10:00:00Z", "2026-12-15T09:00:00Z"},
		{"0 9 15 * 1-7", "2026-11-16T10:00:00Z", "2026-12-15T09:00:00Z"},
		{"0 9 15 * 0,1,2,3,4,5,6", "2026-11-16T10:00:00Z", "2026-12-15T09:00:00Z"},
		{"0 9 15 * 1,2,3,4,5,6,7", "2026-11-16T10:00:00Z", "2026-12-15T09:00:00Z"},
		// Both fields full-coverage: daily, like "* *".
		{"0 9 1-31 * 0-6", "2026-11-15T10:00:00Z", "2026-11-16T09:00:00Z"},
		// Neighbour: partial dow stays restricted, OR semantics
		// preserved (15th OR Mon-Fri; Tue 17th is a weekday).
		{"0 9 15 * 1-5", "2026-11-16T10:00:00Z", "2026-11-17T09:00:00Z"},
		// Neighbour: Sunday-only alias list stays restricted
		// (15th OR Sunday; Sun 22nd comes first).
		{"0 9 15 * 0,7", "2026-11-16T10:00:00Z", "2026-11-22T09:00:00Z"},
	}
	for _, c := range cases {
		after, err := time.Parse(time.RFC3339, c.after)
		if err != nil {
			t.Fatalf("bad test time %q: %v", c.after, err)
		}
		got, err := nextRunAfter(c.expr, after)
		if err != nil {
			t.Errorf("nextRunAfter(%q, %s): %v", c.expr, c.after, err)
			continue
		}
		if want, _ := time.Parse(time.RFC3339, c.want); !got.Equal(want) {
			t.Errorf("nextRunAfter(%q, %s) = %s, want %s",
				c.expr, c.after, got.Format(time.RFC3339), c.want)
		}
	}
}
