package backup

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// bkpsnap1306: Snapshot dir-leg symlink containment. A planted
// symlink at backupDir (default <parent>/.orion-backups) made
// MkdirAll(dst) a no-op through the link and copied the whole
// data dir — config/secrets included — into the link target.
// The final component of backupDir must be refused when it is a
// symlink or not a directory; a symlinked ANCESTOR stays allowed
// (operator home / macOS /var shapes), matching rounds 1267–1305.

func bkpsnap1306Seed(t *testing.T) string {
	t.Helper()
	dataDir := filepath.Join(t.TempDir(), "orion")
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dataDir, "config.json"), []byte(`{"secret":true}`), 0o600); err != nil {
		t.Fatal(err)
	}
	return dataDir
}

func TestBkpsnap1306SymlinkedBackupDirRefused(t *testing.T) {
	dataDir := bkpsnap1306Seed(t)
	outside := t.TempDir()
	backupDir := filepath.Join(t.TempDir(), ".orion-backups")
	if err := os.Symlink(outside, backupDir); err != nil {
		t.Fatal(err)
	}
	if _, err := Snapshot(dataDir, backupDir); err == nil {
		t.Fatal("Snapshot through symlinked backup dir: want error, got nil")
	} else if !strings.Contains(err.Error(), "symlink") {
		t.Fatalf("Snapshot error should name the symlink refusal, got: %v", err)
	}
	entries, err := os.ReadDir(outside)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("snapshot escaped into symlink target: %d entries written outside", len(entries))
	}
}

func TestBkpsnap1306NonDirBackupDirRefused(t *testing.T) {
	dataDir := bkpsnap1306Seed(t)
	backupDir := filepath.Join(t.TempDir(), ".orion-backups")
	if err := os.WriteFile(backupDir, []byte("planted"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Snapshot(dataDir, backupDir); err == nil {
		t.Fatal("Snapshot with regular-file backup dir: want error, got nil")
	}
	data, err := os.ReadFile(backupDir)
	if err != nil || string(data) != "planted" {
		t.Fatalf("planted file must be untouched, got %q err %v", data, err)
	}
}

func TestBkpsnap1306SymlinkedAncestorAllowed(t *testing.T) {
	dataDir := bkpsnap1306Seed(t)
	realParent := t.TempDir()
	linkParent := filepath.Join(t.TempDir(), "link-parent")
	if err := os.Symlink(realParent, linkParent); err != nil {
		t.Fatal(err)
	}
	backupDir := filepath.Join(linkParent, ".orion-backups")
	dst, err := Snapshot(dataDir, backupDir)
	if err != nil {
		t.Fatalf("Snapshot under symlinked ancestor: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dst, manifestFileName)); err != nil {
		t.Fatalf("manifest missing in snapshot: %v", err)
	}
	// The snapshot really landed under the resolved ancestor.
	entries, err := os.ReadDir(filepath.Join(realParent, ".orion-backups"))
	if err != nil || len(entries) != 1 {
		t.Fatalf("want 1 snapshot under real ancestor, got %d entries err %v", len(entries), err)
	}
}

func TestBkpsnap1306MissingNestedBackupDirCreated(t *testing.T) {
	dataDir := bkpsnap1306Seed(t)
	backupDir := filepath.Join(t.TempDir(), "a", "b", ".orion-backups")
	dst, err := Snapshot(dataDir, backupDir)
	if err != nil {
		t.Fatalf("Snapshot with missing nested backup dir: %v", err)
	}
	got, err := os.ReadFile(filepath.Join(dst, "data", "config.json"))
	if err != nil || string(got) != `{"secret":true}` {
		t.Fatalf("snapshot config = %q err %v", got, err)
	}
	if info, err := os.Lstat(dst); err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		t.Fatalf("snapshot dir must be a plain directory: %v %v", info, err)
	}
}
