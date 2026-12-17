package backup

import (
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
)

// modeCapSeedSnapshot snapshots files (rel -> mode) with fixed
// content and returns the snapshot path. Modes are chmodded
// explicitly so the seed is umask-independent.
func modeCapSeedSnapshot(t *testing.T, files map[string]fs.FileMode) string {
	t.Helper()
	dataDir := filepath.Join(t.TempDir(), "orion")
	backupDir := filepath.Join(t.TempDir(), "backups")
	for rel, mode := range files {
		p := filepath.Join(dataDir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatalf("mkdir for %s: %v", rel, err)
		}
		if err := os.WriteFile(p, []byte("content-"+rel), 0o600); err != nil {
			t.Fatalf("write %s: %v", rel, err)
		}
		if err := os.Chmod(p, mode); err != nil {
			t.Fatalf("chmod %s: %v", rel, err)
		}
	}
	snap, err := Snapshot(dataDir, backupDir)
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	return snap
}

// modeCapRewriteManifestModes hand-edits manifest modes, the
// crafted-manifest leg: hashes/sizes stay valid, only Mode lies.
func modeCapRewriteManifestModes(t *testing.T, snap string, modes map[string]fs.FileMode) {
	t.Helper()
	manData, err := os.ReadFile(filepath.Join(snap, manifestFileName))
	if err != nil {
		t.Fatalf("read manifest: %v", err)
	}
	var man manifest
	if err := json.Unmarshal(manData, &man); err != nil {
		t.Fatalf("decode manifest: %v", err)
	}
	for i := range man.Files {
		if mode, ok := modes[man.Files[i].Path]; ok {
			man.Files[i].Mode = mode
		}
	}
	manData, err = json.MarshalIndent(man, "", "  ")
	if err != nil {
		t.Fatalf("encode manifest: %v", err)
	}
	if err := os.WriteFile(filepath.Join(snap, manifestFileName), manData, 0o600); err != nil {
		t.Fatalf("write manifest: %v", err)
	}
}

func modeCapRestoredMode(t *testing.T, target, rel string) fs.FileMode {
	t.Helper()
	fi, err := os.Stat(filepath.Join(target, filepath.FromSlash(rel)))
	if err != nil {
		t.Fatalf("stat restored %s: %v", rel, err)
	}
	return fi.Mode()
}

// TestBackupModeCapCraftedManifest (P1-5 partial, r230): a crafted
// manifest must not restore group/other-writable files, and
// setuid/setgid/sticky bits must never survive restore.
func TestBackupModeCapCraftedManifest(t *testing.T) {
	snap := modeCapSeedSnapshot(t, map[string]fs.FileMode{
		"config.json": 0o600,
		"a.json":      0o600,
		"b.json":      0o600,
		"c.json":      0o600,
	})
	modeCapRewriteManifestModes(t, snap, map[string]fs.FileMode{
		"config.json": 0o777,
		"a.json":      0o666,
		"b.json":      fs.ModeSetuid | fs.ModeSetgid | 0o777,
		"c.json":      fs.ModeSticky | 0o770,
	})
	target := filepath.Join(t.TempDir(), "restored")
	if err := Restore(snap, target); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	want := map[string]fs.FileMode{
		"config.json": 0o755,
		"a.json":      0o644,
		"b.json":      0o755,
		"c.json":      0o750,
	}
	for rel, wantMode := range want {
		got := modeCapRestoredMode(t, target, rel)
		if got.Perm() != wantMode {
			t.Errorf("restored %s perm = %04o, want capped %04o", rel, got.Perm(), wantMode)
		}
		if got&(fs.ModeSetuid|fs.ModeSetgid|fs.ModeSticky) != 0 {
			t.Errorf("restored %s mode = %v, want no setuid/setgid/sticky", rel, got)
		}
	}
}

// TestBackupModeCapInnocentUnchanged (r230): normal modes restore
// exactly, executable bit included, and restored dirs stay 0o700
// (directories are not in the manifest).
func TestBackupModeCapInnocentUnchanged(t *testing.T) {
	files := map[string]fs.FileMode{
		"config.json":      0o600,
		"notes.md":         0o644,
		"scripts/run.sh":   0o755,
		"private/key.json": 0o640,
		"owner-only.sh":    0o700,
	}
	snap := modeCapSeedSnapshot(t, files)
	target := filepath.Join(t.TempDir(), "restored")
	if err := Restore(snap, target); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	for rel, wantMode := range files {
		if got := modeCapRestoredMode(t, target, rel); got.Perm() != wantMode {
			t.Errorf("restored %s perm = %04o, want unchanged %04o", rel, got.Perm(), wantMode)
		}
	}
	if got := modeCapRestoredMode(t, target, "scripts"); got.Perm() != 0o700 {
		t.Errorf("restored scripts dir perm = %04o, want 0700", got.Perm())
	}
}

// TestBackupModeCapAbsurdRefusedWhole (r230): absurd manifest
// modes (zero, type bits, arbitrary high bits) refuse the whole
// restore before anything is written.
func TestBackupModeCapAbsurdRefusedWhole(t *testing.T) {
	for name, absurd := range map[string]fs.FileMode{
		"zero":      0,
		"writeonly": 0o022,
		"dir-bit":   fs.ModeDir | 0o755,
		"symlink":   fs.ModeSymlink | 0o777,
		"high-bits": fs.FileMode(1<<30) | 0o644,
	} {
		t.Run(name, func(t *testing.T) {
			snap := modeCapSeedSnapshot(t, map[string]fs.FileMode{
				"good.json": 0o600,
				"bad.json":  0o600,
			})
			modeCapRewriteManifestModes(t, snap, map[string]fs.FileMode{"bad.json": absurd})
			target := filepath.Join(t.TempDir(), "restored")
			if err := Restore(snap, target); err == nil {
				t.Fatalf("Restore with absurd mode %v: expected error, got nil", absurd)
			}
			if entries, _ := os.ReadDir(target); len(entries) != 0 {
				t.Errorf("refused restore wrote %d entries, want none", len(entries))
			}
		})
	}
}
