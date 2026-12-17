package core

// statecap35fix r294 leg 3 (Vega FIX-NEEDED 3ba6f46c):
// journal load counters counted only loaded files, so many
// just-over-remaining files were each read whole and
// skipped uncounted — unbounded startup read IO. Skipped
// files must be size-pre-checked (not read) and counted
// toward a bounded scan budget, so the scan stops instead
// of reaching arbitrarily old files. Newest records and
// innocent dirs are preserved (advisory fail-open).

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func plantJournalSized(t *testing.T, dir string, id int64, size int64, withRecord bool) {
	t.Helper()
	p := filepath.Join(dir, fmt.Sprintf("%d.jsonl", id))
	var content []byte
	if withRecord {
		content = []byte(fmt.Sprintf(`{"update_id":%d,"occurrence":0,"tool":"echo","arguments":"{}","result":"r%d","recorded_at":"2026-12-17T00:00:00Z"}`+"\n", id, id))
	}
	if err := os.WriteFile(p, content, 0o600); err != nil {
		t.Fatal(err)
	}
	if size > int64(len(content)) {
		if err := os.Truncate(p, size); err != nil {
			t.Fatal(err)
		}
	}
}

func TestStatecap35FixJournalSkipScanBounded(t *testing.T) {
	dir := t.TempDir()
	// Oldest tiny file with a real record.
	plantJournalSized(t, dir, 1, 0, true)
	// 50 x 2MiB files: each over the ~1MiB remaining after
	// the newest loads, so each is skipped.
	for id := int64(2); id <= 51; id++ {
		plantJournalSized(t, dir, id, 2<<20, false)
	}
	// Newest 63MiB file with a real record loads first.
	plantJournalSized(t, dir, 52, 63<<20, true)

	j, err := NewToolJournal(dir)
	if err != nil {
		t.Fatal(err)
	}
	if got, _, ok := j.Lookup(52, "echo", "{}", 0); !ok || got != "r52" {
		t.Fatalf("newest Lookup = %q, %v; want r52, true", got, ok)
	}
	if _, _, ok := j.Lookup(1, "echo", "{}", 0); ok {
		t.Fatal("scan read/skipped 50 files uncounted and reached the oldest file; skip-scan work unbounded")
	}
}
