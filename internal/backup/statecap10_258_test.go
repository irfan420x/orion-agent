package backup

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

// statecap10 r258: manifest reads were plain unbounded os.ReadFile
// and hash/copy plain os.Open — a FIFO manifest/entry hung
// List/Restore forever, a symlink entry pulled an outside file in
// despite the package's never-follow policy.

func statecap10NoBlock(t *testing.T, what string, fn func() error) error {
	t.Helper()
	done := make(chan error, 1)
	go func() { done <- fn() }()
	select {
	case err := <-done:
		return err
	case <-time.After(5 * time.Second):
		t.Fatalf("%s blocked >5s", what)
		return nil
	}
}

func statecap10CraftSnapshot(t *testing.T, files []manifestFile) string {
	t.Helper()
	snap := filepath.Join(t.TempDir(), "snap")
	if err := os.MkdirAll(snap, 0o700); err != nil {
		t.Fatal(err)
	}
	man := manifest{Version: manifestVersion, CreatedAt: time.Now(), Files: files}
	data, err := json.Marshal(man)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(snap, manifestFileName), data, 0o600); err != nil {
		t.Fatal(err)
	}
	return snap
}

func TestStatecap10BackupManifestFIFORefusedNoBlock(t *testing.T) {
	root := t.TempDir()
	snap := filepath.Join(root, "snap")
	if err := os.MkdirAll(snap, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(filepath.Join(snap, manifestFileName), 0o600); err != nil {
		t.Skipf("mkfifo: %v", err)
	}
	var infos []SnapshotInfo
	err := statecap10NoBlock(t, "List FIFO manifest", func() error {
		var lerr error
		infos, lerr = List(root)
		return lerr
	})
	if err != nil || len(infos) != 0 {
		t.Fatalf("List FIFO manifest: infos=%v err=%v, want skip leg", infos, err)
	}
	err = statecap10NoBlock(t, "Restore FIFO manifest", func() error {
		return Restore(snap, filepath.Join(t.TempDir(), "data"))
	})
	if err == nil {
		t.Fatal("Restore FIFO manifest: want error, got nil")
	}
}

func TestStatecap10BackupManifestSymlinkAndOversizeRefused(t *testing.T) {
	good := statecap10CraftSnapshot(t, nil)
	root := filepath.Dir(good)
	// Symlink manifest pointing at the valid one.
	linkSnap := filepath.Join(root, "linksnap")
	if err := os.MkdirAll(linkSnap, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(good, manifestFileName), filepath.Join(linkSnap, manifestFileName)); err != nil {
		t.Fatal(err)
	}
	if err := Restore(linkSnap, filepath.Join(t.TempDir(), "data")); err == nil {
		t.Fatal("Restore symlink manifest: want error, got nil")
	}
	// Oversize sparse manifest.
	bigSnap := filepath.Join(root, "bigsnap")
	if err := os.MkdirAll(bigSnap, 0o700); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(filepath.Join(bigSnap, manifestFileName))
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(17 << 20); err != nil {
		t.Fatal(err)
	}
	f.Close()
	if err := Restore(bigSnap, filepath.Join(t.TempDir(), "data")); err == nil {
		t.Fatal("Restore oversize manifest: want error, got nil")
	}
	infos, err := List(root)
	if err != nil || len(infos) != 1 || infos[0].Path != good {
		t.Fatalf("List: infos=%v err=%v, want only the good snapshot", infos, err)
	}
}

func TestStatecap10BackupEntryFIFOAndSymlinkRefused(t *testing.T) {
	content := []byte("outside secret")
	sum := sha256.Sum256(content)
	entry := manifestFile{Path: "config.json", Size: int64(len(content)), SHA256: hex.EncodeToString(sum[:]), Mode: 0o600}

	fifoSnap := statecap10CraftSnapshot(t, []manifestFile{entry})
	if err := syscall.Mkfifo(filepath.Join(fifoSnap, "config.json"), 0o600); err != nil {
		t.Skipf("mkfifo: %v", err)
	}
	err := statecap10NoBlock(t, "Restore FIFO entry", func() error {
		return Restore(fifoSnap, filepath.Join(t.TempDir(), "data"))
	})
	if err == nil {
		t.Fatal("Restore FIFO entry: want error, got nil")
	}

	outside := filepath.Join(t.TempDir(), "outside.json")
	if err := os.WriteFile(outside, content, 0o600); err != nil {
		t.Fatal(err)
	}
	linkSnap := statecap10CraftSnapshot(t, []manifestFile{entry})
	if err := os.Symlink(outside, filepath.Join(linkSnap, "config.json")); err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(t.TempDir(), "data")
	if err := Restore(linkSnap, dst); err == nil {
		t.Fatal("Restore symlink entry: want error, got nil")
	}
	if _, err := os.Stat(filepath.Join(dst, "config.json")); !os.IsNotExist(err) {
		t.Fatalf("symlink entry content restored, stat err=%v", err)
	}
}

func TestStatecap10BackupInnocentRoundtripExact(t *testing.T) {
	dataDir := filepath.Join(t.TempDir(), "data")
	want := rc23W3SeedDataDir(t, dataDir)
	backupDir := filepath.Join(t.TempDir(), "backups")
	snap, err := Snapshot(dataDir, backupDir)
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	infos, err := List(backupDir)
	if err != nil || len(infos) != 1 || infos[0].Path != snap || infos[0].Files != len(want) {
		t.Fatalf("List: infos=%v err=%v", infos, err)
	}
	restored := filepath.Join(t.TempDir(), "restored")
	if err := Restore(snap, restored); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	for rel, content := range want {
		got, err := os.ReadFile(filepath.Join(restored, filepath.FromSlash(rel)))
		if err != nil || string(got) != content {
			t.Fatalf("%s: got %q err=%v want %q", rel, got, err, content)
		}
	}
}
