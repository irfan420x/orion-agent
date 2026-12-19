package tools

import (
	"testing"
	"time"
)

// cronstar614: a day field spelled with full coverage ("*/1",
// "1-31", "0-7") is unrestricted, exactly like "*". Before the fix
// parseCronField set star only for the literal "*", so dayMatches
// applied dom/dow OR semantics to a field matching every day and
// the restricted partner field was ignored — a Monday job fired
// daily. 2026-11-15 is a Sunday, 2026-11-16 a Monday.
func TestCronStar614FullCoverageDayFieldIsUnrestricted(t *testing.T) {
	cases := []struct {
		expr  string
		after string
		want  string
	}{
		// Full-coverage dom: dow (Monday) decides.
		{"0 9 */1 * 1", "2026-11-16T10:00:00Z", "2026-11-23T09:00:00Z"},
		{"0 9 1-31 * 1", "2026-11-16T10:00:00Z", "2026-11-23T09:00:00Z"},
		// Full-coverage dow: dom (15th) decides.
		{"0 9 15 * */1", "2026-11-16T10:00:00Z", "2026-12-15T09:00:00Z"},
		{"0 9 15 * 0-7", "2026-11-16T10:00:00Z", "2026-12-15T09:00:00Z"},
		// Both full-coverage: daily, like "* *".
		{"0 9 */1 * */1", "2026-11-15T10:00:00Z", "2026-11-16T09:00:00Z"},
		// Control: literal star already behaved this way.
		{"0 9 * * 1", "2026-11-16T10:00:00Z", "2026-11-23T09:00:00Z"},
		// Neighbour: partial step stays restricted, OR semantics
		// preserved (odd dom OR Monday; Tue 17th is odd).
		{"0 9 */2 * 1", "2026-11-16T10:00:00Z", "2026-11-17T09:00:00Z"},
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
