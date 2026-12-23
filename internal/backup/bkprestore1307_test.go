package backup

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// bkprestore1307: Restore/List/Prune roots and snapshot-side
// intermediate dirs were unbound — a planted symlink at backupDir
// made List report (and Prune RemoveAll) snapshots in the link
// target, a symlinked snapshotPath/dataDir root was read/written
// through, and a symlinked intermediate dir inside a snapshot let
// a crafted manifest pull an outside file into the data dir
// (O_NOFOLLOW binds only the leaf).

func bkprestore1307Snapshot(t *testing.T) (snap, backupDir string) {
	t.Helper()
	dataDir := filepath.Join(t.TempDir(), "orion")
	backupDir = filepath.Join(t.TempDir(), "backups")
	rc23W3SeedDataDir(t, dataDir)
	snap, err := Snapshot(dataDir, backupDir)
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	return snap, backupDir
}

func TestBkprestore1307ListPruneSymlinkedBackupDirRefused(t *testing.T) {
	_, realBackups := bkprestore1307Snapshot(t)
	link := filepath.Join(t.TempDir(), ".orion-backups")
	if err := os.Symlink(realBackups, link); err != nil {
		t.Fatal(err)
	}
	if _, err := List(link); err == nil {
		t.Fatal("List through symlinked backupDir: want error, got nil")
	}
	removed, err := Prune(link, 0)
	if err == nil {
		t.Fatalf("Prune through symlinked backupDir: want error, removed %v", removed)
	}
	entries, err := os.ReadDir(realBackups)
	if err != nil || len(entries) != 1 {
		t.Fatalf("outside snapshots after refused Prune: entries=%v err=%v, want 1 intact", entries, err)
	}
}

func TestBkprestore1307RestoreSymlinkedSnapshotPathRefused(t *testing.T) {
	snap, _ := bkprestore1307Snapshot(t)
	link := filepath.Join(t.TempDir(), "snap-link")
	if err := os.Symlink(snap, link); err != nil {
		t.Fatal(err)
	}
	dataDir := filepath.Join(t.TempDir(), "orion")
	if err := Restore(link, dataDir); err == nil {
		t.Fatal("Restore from symlinked snapshotPath: want error, got nil")
	}
	if _, err := os.Stat(filepath.Join(dataDir, "config.json")); !os.IsNotExist(err) {
		t.Fatalf("refused Restore wrote into data dir: stat err=%v", err)
	}
}

func TestBkprestore1307RestoreSymlinkedDataDirRefused(t *testing.T) {
	snap, _ := bkprestore1307Snapshot(t)
	target := filepath.Join(t.TempDir(), "victim")
	if err := os.MkdirAll(target, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(target, "config.json"), []byte("victim"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "orion")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	if err := Restore(snap, link); err == nil {
		t.Fatal("Restore into symlinked dataDir: want error, got nil")
	}
	got, err := os.ReadFile(filepath.Join(target, "config.json"))
	if err != nil || string(got) != "victim" {
		t.Fatalf("link target config.json = %q err=%v, want untouched victim", got, err)
	}
}

func TestBkprestore1307RestoreSnapshotIntermediateSymlinkRefused(t *testing.T) {
	outside := t.TempDir()
	secret := []byte("outside-secret")
	if err := os.WriteFile(filepath.Join(outside, "secret.txt"), secret, 0o600); err != nil {
		t.Fatal(err)
	}
	snap := filepath.Join(t.TempDir(), "snap")
	if err := os.MkdirAll(snap, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(snap, "sub")); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(secret)
	man := manifest{Version: manifestVersion, CreatedAt: time.Now(), Files: []manifestFile{
		{Path: "sub/secret.txt", Size: int64(len(secret)), SHA256: hex.EncodeToString(sum[:]), Mode: 0o600},
	}}
	data, err := json.Marshal(man)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(snap, manifestFileName), data, 0o600); err != nil {
		t.Fatal(err)
	}
	dataDir := filepath.Join(t.TempDir(), "orion")
	if err := Restore(snap, dataDir); err == nil {
		t.Fatal("Restore with symlinked intermediate snapshot dir: want error, got nil")
	}
	if _, err := os.Stat(filepath.Join(dataDir, "sub", "secret.txt")); !os.IsNotExist(err) {
		t.Fatalf("outside file restored through intermediate symlink: stat err=%v", err)
	}
}

func TestBkprestore1307PinsAbsentAndSymlinkedAncestor(t *testing.T) {
	// Absent backupDir: List stays nil, nil.
	snaps, err := List(filepath.Join(t.TempDir(), "missing"))
	if err != nil || snaps != nil {
		t.Fatalf("List(missing) = %v, %v; want nil, nil", snaps, err)
	}
	// Symlinked ancestor (operator home / macOS /var shape) works
	// for List, Prune and Restore; only the named root is bound.
	snap, backupDir := bkprestore1307Snapshot(t)
	ancestorLink := filepath.Join(t.TempDir(), "home-link")
	if err := os.Symlink(filepath.Dir(backupDir), ancestorLink); err != nil {
		t.Fatal(err)
	}
	viaAncestor := filepath.Join(ancestorLink, filepath.Base(backupDir))
	snaps, err = List(viaAncestor)
	if err != nil || len(snaps) != 1 {
		t.Fatalf("List via symlinked ancestor = %v, %v; want 1 snapshot", snaps, err)
	}
	dataDir := filepath.Join(t.TempDir(), "orion")
	if err := Restore(snap, dataDir); err != nil {
		t.Fatalf("normal Restore: %v", err)
	}
	removed, err := Prune(backupDir, 0)
	if err != nil || len(removed) != 1 {
		t.Fatalf("normal Prune = %v, %v; want 1 removed", removed, err)
	}
}
