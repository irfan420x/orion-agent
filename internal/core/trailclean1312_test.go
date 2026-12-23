package core

// trailclean1312: Vega residual on jrndir1305 — the journal-dir
// refusal Lstat'ed the raw spelling, and Lstat("link/") /
// Lstat("link/.") report the target directory, so a symlinked
// journal dir spelled with a trailing slash or dot component
// skipped the refusal (production Join-builds the path, but the
// helper must not depend on caller spelling). The helper must
// Clean before Lstat, while a real dir spelled the same way
// keeps working.

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestTrailclean1312SymlinkJournalDirTrailingSpellingsRefused(t *testing.T) {
	base := t.TempDir()
	outside := filepath.Join(base, "outside")
	if err := os.MkdirAll(outside, 0o755); err != nil {
		t.Fatal(err)
	}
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
	for _, spelling := range []string{dir + "/", dir + "/.", dir + "/./"} {
		j, err := NewToolJournal(spelling)
		if err == nil {
			t.Fatalf("NewToolJournal(%q) succeeded (journal=%v); want refusal", spelling, j)
		}
		if _, err := os.Stat(old); err != nil {
			t.Fatalf("outside journal file was pruned through %q: %v", spelling, err)
		}
	}
}

func TestTrailclean1312RealJournalDirTrailingSlashPreserved(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "tool-journal")
	j, err := NewToolJournal(dir + "/")
	if err != nil {
		t.Fatalf("NewToolJournal(real dir with trailing slash): %v", err)
	}
	if j == nil {
		t.Fatal("NewToolJournal(real dir with trailing slash) returned nil journal")
	}
}
