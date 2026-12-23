package core

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// jrndir1305: dir-leg symlink containment for the tool journal.
// A planted symlink at <DataDir>/tool-journal made MkdirAll a
// no-op and every leg escaped into the link target: load
// imported outside replay records, Record appended outside, and
// prune deleted outside *.jsonl files older than retention.
// The caller is fail-open (app.go: error -> daemon runs without
// a journal), so refusal preserves existing semantics.

// Symlinked journal dir at open: refused, and the outside dir's
// old journal file is neither loaded nor pruned away.
func TestToolJournalSymlinkedDirRefused1305(t *testing.T) {
	base := t.TempDir()
	outside := filepath.Join(base, "outside")
	if err := os.MkdirAll(outside, 0o755); err != nil {
		t.Fatal(err)
	}
	// Old outside record: prune at open would delete it, load
	// would index it (update 42) if the escape were live.
	old := filepath.Join(outside, "42.jsonl")
	line := `{"update_id":42,"occurrence":0,"tool":"shell","arguments":"{}","result":"planted","recorded_at":"2026-01-01T00:00:00Z"}` + "\n"
	if err := os.WriteFile(old, []byte(line), 0o600); err != nil {
		t.Fatal(err)
	}
	stale := time.Now().Add(-48 * time.Hour)
	if err := os.Chtimes(old, stale, stale); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(base, "tool-journal")
	if err := os.Symlink(outside, dir); err != nil {
		t.Fatal(err)
	}
	j, err := NewToolJournal(dir)
	if err == nil {
		t.Fatalf("NewToolJournal(symlinked dir) succeeded (journal=%v); want refusal", j)
	}
	if _, err := os.Stat(old); err != nil {
		t.Fatalf("outside journal file was pruned through the symlink: %v", err)
	}
}

// Dir swapped for a symlink after construction: Record refuses
// (no append outside) and the Record-triggered prune deletes
// nothing outside.
func TestToolJournalDirSwappedAfterOpen1305(t *testing.T) {
	base := t.TempDir()
	dir := filepath.Join(base, "tool-journal")
	j, err := NewToolJournal(dir)
	if err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(base, "outside")
	if err := os.MkdirAll(outside, 0o755); err != nil {
		t.Fatal(err)
	}
	old := filepath.Join(outside, "7.jsonl")
	if err := os.WriteFile(old, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	stale := time.Now().Add(-48 * time.Hour)
	if err := os.Chtimes(old, stale, stale); err != nil {
		t.Fatal(err)
	}
	// Swap the real dir for a symlink to outside, and force the
	// hourly prune leg to fire on the next Record.
	if err := os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, dir); err != nil {
		t.Fatal(err)
	}
	j.lastPrune = time.Now().Add(-2 * time.Hour)
	if err := j.Record(99, "shell", "{}", "result", 0, false); err == nil {
		t.Fatal("Record through swapped symlinked dir succeeded; want refusal")
	}
	if _, err := os.Stat(filepath.Join(outside, "99.jsonl")); !os.IsNotExist(err) {
		t.Fatalf("record escaped into outside dir (stat err=%v)", err)
	}
	if _, err := os.Stat(old); err != nil {
		t.Fatalf("outside journal file was pruned through the swapped symlink: %v", err)
	}
}

// A symlinked ANCESTOR still works: only the journal dir's own
// final component is refused (legit ~/.orion under a symlinked
// home prefix keeps working).
func TestToolJournalSymlinkedAncestorAllowed1305(t *testing.T) {
	base := t.TempDir()
	realParent := filepath.Join(base, "real")
	if err := os.MkdirAll(realParent, 0o755); err != nil {
		t.Fatal(err)
	}
	linkParent := filepath.Join(base, "link")
	if err := os.Symlink(realParent, linkParent); err != nil {
		t.Fatal(err)
	}
	j, err := NewToolJournal(filepath.Join(linkParent, "tool-journal"))
	if err != nil {
		t.Fatalf("NewToolJournal under symlinked ancestor refused: %v", err)
	}
	if err := j.Record(5, "shell", "{}", "ok", 0, false); err != nil {
		t.Fatalf("Record under symlinked ancestor failed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(realParent, "tool-journal", "5.jsonl")); err != nil {
		t.Fatalf("record not in real journal dir: %v", err)
	}
}

// Target-file symlink inside a real journal dir stays refused
// (existing O_NOFOLLOW leg, pinned so the dir fix cannot
// regress it).
func TestToolJournalTargetFileSymlinkRefused1305(t *testing.T) {
	base := t.TempDir()
	dir := filepath.Join(base, "tool-journal")
	j, err := NewToolJournal(dir)
	if err != nil {
		t.Fatal(err)
	}
	victim := filepath.Join(base, "victim.txt")
	if err := os.WriteFile(victim, []byte("keep\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(victim, filepath.Join(dir, "11.jsonl")); err != nil {
		t.Fatal(err)
	}
	if err := j.Record(11, "shell", "{}", "result", 0, false); err == nil {
		t.Fatal("Record onto symlinked target file succeeded; want refusal")
	}
	data, err := os.ReadFile(victim)
	if err != nil || string(data) != "keep\n" {
		t.Fatalf("victim file modified through symlink: %q err=%v", data, err)
	}
}
