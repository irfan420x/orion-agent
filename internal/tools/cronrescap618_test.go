package tools

import (
	"strings"
	"testing"
	"unicode/utf8"
)

// cronrescap618: LastResult was the last unbounded stored cron
// string. Outcome errors are stored as "error: %v" with the
// runner error verbatim (secret-redacted only), so a huge
// provider/tool error inflated cron.json and was echoed
// unbounded in cron_list/watch output; a hand-edited overlong
// LastResult passed validateCronJobs untouched while every
// sibling field is capped. The cap truncates (never
// quarantines): LastResult is diagnostic only, so a valid job
// must not stop firing over its last error text.
func TestCronResCap618OverlongLastResultTruncatedNotQuarantined(t *testing.T) {
	j := CronJob{
		ID: "cron_x", ChatID: 111, Requester: 111, Prompt: "x",
		Expression: "0 9 * * *",
		CreatedAt:  "2026-11-15T00:00:00Z", NextRun: "2099-01-01T00:00:00Z",
		// Multibyte runes: truncation must be rune-safe.
		LastResult: "error: " + strings.Repeat("é", 2000),
	}
	doc := validateCronJobs([]*CronJob{&j}, 111)
	if len(doc.validJobs()) != 1 {
		t.Fatalf("overlong LastResult quarantined the job: %+v", doc.quarantined())
	}
	if n := utf8.RuneCountInString(j.LastResult); n > 512 {
		t.Errorf("LastResult = %d runes after validate, want <= 512", n)
	}
	if !utf8.ValidString(j.LastResult) {
		t.Errorf("LastResult truncated mid-rune: %q", j.LastResult[len(j.LastResult)-8:])
	}
	if !strings.HasPrefix(j.LastResult, "error: ") {
		t.Errorf("LastResult lost its prefix: %.20q", j.LastResult)
	}
	// Neighbour: ordinary results untouched, byte-identical.
	j2 := j
	j2.LastResult = "ok"
	validateCronJobs([]*CronJob{&j2}, 111)
	if j2.LastResult != "ok" {
		t.Errorf("ordinary LastResult mutated: %q", j2.LastResult)
	}
}
