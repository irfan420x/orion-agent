package tools

import (
	"strings"
	"testing"
)

// cronidcap617: the stored job ID was the only cron field with
// no load-time length bound (prompt/expression/timezone/
// provider/model are all capped in validateCronJobs).
// cron_cancel and cron_enable reject a job_id argument over
// cronMaxJobIDRunes (64) before any lookup, and minted IDs are
// "cron_"+16 hex = 21 chars — so a hand-edited job whose ID is
// over 64 runes validated as live (fires, listed) yet could
// never be cancelled or disabled through the tools.
func TestCronIDCap617OverlongStoredIDQuarantined(t *testing.T) {
	base := CronJob{
		ChatID: 42, Requester: 42, Expression: "0 9 * * *",
		Prompt: "x", CreatedAt: "2026-01-01T00:00:00Z", NextRun: "2026-01-02T09:00:00Z",
	}
	over := base
	over.ID = "cron_" + strings.Repeat("a", 200)
	doc := validateCronJobs([]*CronJob{&over}, 42)
	if len(doc.validJobs()) != 0 || len(doc.quarantined()) != 1 {
		t.Fatalf("overlong stored id: valid=%d quarantined=%d, want quarantined",
			len(doc.validJobs()), len(doc.quarantined()))
	}
	if reason := doc.quarantined()[0].reason; strings.Contains(reason, over.ID) {
		t.Errorf("quarantine reason echoes the unbounded id (%d chars)", len(reason))
	}
	// Neighbour: an ID exactly at the cancel/enable bound and a
	// minted-shape ID both stay valid.
	for _, id := range []string{strings.Repeat("b", cronMaxJobIDRunes), "cron_0123456789abcdef"} {
		j := base
		j.ID = id
		if doc := validateCronJobs([]*CronJob{&j}, 42); len(doc.validJobs()) != 1 {
			t.Errorf("id of %d runes quarantined: %+v", len(id), doc.quarantined())
		}
	}
	// Neighbour: duplicate overlong IDs quarantine without the
	// duplicate reason echoing the unbounded ID either.
	a, b := over, over
	doc = validateCronJobs([]*CronJob{&a, &b}, 42)
	if len(doc.validJobs()) != 0 || len(doc.quarantined()) != 2 {
		t.Fatalf("duplicate overlong ids: valid=%d quarantined=%d, want both quarantined",
			len(doc.validJobs()), len(doc.quarantined()))
	}
	for _, q := range doc.quarantined() {
		if strings.Contains(q.reason, over.ID) {
			t.Errorf("duplicate reason echoes the unbounded id (%d chars)", len(q.reason))
		}
	}
}
