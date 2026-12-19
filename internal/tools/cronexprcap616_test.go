package tools

import (
	"fmt"
	"strings"
	"testing"
)

// cronexprcap616: the cron expression was the only stored cron
// field with no length bound (prompt/timezone/provider/model/id
// are all capped). A valid duplicate list ("0,0,0,...") of any
// size parsed, was stored verbatim in cron.json, and was
// re-parsed on every validateCronJobs load, claim/fire and list.
// The longest distinct-value explicit spelling of all five
// fields is 358 chars, so the 512-rune cap rejects only
// duplicate/padding waste, never a real schedule.
func TestCronExprCap616OverlongExpressionRejected(t *testing.T) {
	// Valid syntax, pure duplication: 600 runes of minute list.
	over := strings.Repeat("0,", 300) + "0 9 * * *"
	if _, err := parseCronExpression(over); err == nil {
		t.Errorf("parseCronExpression(%d-rune duplicate list) succeeded, want cap error", len(over))
	} else if len(err.Error()) > 200 {
		// The error must name the bound, not echo the whole
		// overlong expression back into logs/tool results.
		t.Errorf("cap error echoes expression: %d chars", len(err.Error()))
	}
	// Neighbour: the longest distinct-value explicit spelling
	// (every value of every field listed) still parses.
	list := func(lo, hi int) string {
		parts := make([]string, 0, hi-lo+1)
		for v := lo; v <= hi; v++ {
			parts = append(parts, fmt.Sprint(v))
		}
		return strings.Join(parts, ",")
	}
	full := strings.Join([]string{
		list(0, 59), list(0, 23), list(1, 31), list(1, 12), list(0, 7),
	}, " ")
	if len(full) != 358 {
		t.Fatalf("full explicit spelling = %d chars, want 358", len(full))
	}
	if _, err := parseCronExpression(full); err != nil {
		t.Errorf("parseCronExpression(full explicit 358 chars): %v", err)
	}
	// Neighbour: ordinary expression unaffected.
	if _, err := parseCronExpression("0 9 15 * 1-5"); err != nil {
		t.Errorf("parseCronExpression(ordinary): %v", err)
	}
}
