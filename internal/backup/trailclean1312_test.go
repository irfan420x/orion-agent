package backup

// trailclean1312: Vega residual on bkpsnap1306/bkprestore1307 —
// the root-dir refusals Lstat'ed the raw spelling, and
// Lstat("link/") / Lstat("link/.") report the target directory.
// List/Prune take the operator backupDir spelling raw, so a
// trailing slash or dot component reopened the deletion escape.
// Snapshot/Restore already filepath.Abs their roots (Abs
// Cleans), pinned below; the helpers must Clean before Lstat
// regardless of caller, while real dirs spelled the same way
// and absent dirs keep working.

import (
	"os"
	"path/filepath"
	"testing"
)

func TestTrailclean1312SymlinkBackupDirTrailingSpellingsRefused(t *testing.T) {
	snap, realBackups := bkprestore1307Snapshot(t)
	link := filepath.Join(t.TempDir(), ".orion-backups")
	if err := os.Symlink(realBackups, link); err != nil {
		t.Fatal(err)
	}
	for _, spelling := range []string{link + "/", link + "/.", link + "/./"} {
		if _, err := List(spelling); err == nil {
			t.Fatalf("List(%q) through symlinked backupDir: want error, got nil", spelling)
		}
		removed, err := Prune(spelling, 0)
		if err == nil {
			t.Fatalf("Prune(%q) through symlinked backupDir: want error, removed %v", spelling, removed)
		}
		entries, err := os.ReadDir(realBackups)
		if err != nil || len(entries) != 1 {
			t.Fatalf("outside snapshots after refused Prune(%q): entries=%v err=%v, want 1 intact", spelling, entries, err)
		}
	}
	// Abs-canonicalised legs stay refused under trailing
	// spellings (pins: these passed before the helper Clean).
	dataDir := filepath.Join(t.TempDir(), "orion")
	rc23W3SeedDataDir(t, dataDir)
	if _, err := Snapshot(dataDir, link+"/"); err == nil {
		t.Fatal("Snapshot into symlinked backupDir with trailing slash: want error, got nil")
	}
	snapLink := filepath.Join(t.TempDir(), "snap-link")
	if err := os.Symlink(snap, snapLink); err != nil {
		t.Fatal(err)
	}
	restoreDir := filepath.Join(t.TempDir(), "restore")
	if err := Restore(snapLink+"/", restoreDir); err == nil {
		t.Fatal("Restore from symlinked snapshotPath with trailing slash: want error, got nil")
	}
}

func TestTrailclean1312RealAndAbsentBackupDirTrailingSlashPreserved(t *testing.T) {
	_, realBackups := bkprestore1307Snapshot(t)
	infos, err := List(realBackups + "/")
	if err != nil {
		t.Fatalf("List(real backup dir with trailing slash): %v", err)
	}
	if len(infos) != 1 {
		t.Fatalf("List(real backup dir with trailing slash) = %d snapshots, want 1", len(infos))
	}
	absent := filepath.Join(t.TempDir(), "nope")
	infos, err = List(absent + "/")
	if err != nil || infos != nil {
		t.Fatalf("List(absent dir with trailing slash) = %v, %v; want nil, nil", infos, err)
	}
}
