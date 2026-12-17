package errlog

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// statecap28 r277: rotate's path Chmod/Truncate followed a
// symlink swapped onto errors.log, chmodding/truncating the
// target. Both must refuse (best-effort leg: skip), target intact.

func swapLogForSymlink(t *testing.T, dir, target string) {
	t.Helper()
	if err := os.Remove(Path(dir)); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, Path(dir)); err != nil {
		t.Fatal(err)
	}
}

func TestRotateChmodSymlinkTargetIntact28(t *testing.T) {
	dir := t.TempDir()
	outside := t.TempDir()
	target := filepath.Join(outside, "victim.txt")
	if err := os.WriteFile(target, []byte("victim-data"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(target, 0o644); err != nil { // umask-proof
		t.Fatal(err)
	}
	l, err := Open(dir, Options{MaxBytes: 200, MaxFiles: 3, DedupeWindow: -1})
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	l.Log("error", "test", strings.Repeat("x", 100)+" failure")
	swapLogForSymlink(t, dir, target)
	// Next emit crosses MaxBytes and rotates: rename moves the
	// link to errors.log.1; chmod must not follow it.
	l.Log("error", "test", strings.Repeat("y", 100)+" failure")
	fi, err := os.Stat(target)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o644 {
		t.Fatalf("target perm = %o, want 644 (rotate chmod followed symlink)", fi.Mode().Perm())
	}
	raw, _ := os.ReadFile(target)
	if string(raw) != "victim-data" {
		t.Fatalf("target content = %q, want intact", raw)
	}
}

func TestRotateTruncateSymlinkTargetIntact28(t *testing.T) {
	dir := t.TempDir()
	outside := t.TempDir()
	target := filepath.Join(outside, "victim.txt")
	if err := os.WriteFile(target, []byte("victim-data"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(target, 0o644); err != nil { // umask-proof
		t.Fatal(err)
	}
	// MaxFiles=2: rotate only Removes .1 (fails on non-empty
	// dir) then renames base onto it (fails) — truncate leg.
	l, err := Open(dir, Options{MaxBytes: 200, MaxFiles: 2, DedupeWindow: -1})
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	l.Log("error", "test", strings.Repeat("x", 100)+" failure")
	// Non-empty dir at errors.log.1 makes rename(base, .1) fail,
	// taking the truncate fallback leg.
	if err := os.MkdirAll(Path(dir)+".1", 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(Path(dir)+".1", "keep"), []byte("k"), 0o600); err != nil {
		t.Fatal(err)
	}
	swapLogForSymlink(t, dir, target)
	l.Log("error", "test", strings.Repeat("y", 100)+" failure")
	raw, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != "victim-data" {
		t.Fatalf("target content = %q, want intact (rotate truncate followed symlink)", raw)
	}
}

func TestRotateRegularStillChmod60028(t *testing.T) {
	dir := t.TempDir()
	l, err := Open(dir, Options{MaxBytes: 200, MaxFiles: 3, DedupeWindow: -1})
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	for i := 0; i < 6; i++ {
		l.Log("error", "test", strings.Repeat("x", 100)+" failure")
	}
	fi, err := os.Stat(Path(dir) + ".1")
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Fatalf("rotated perm = %o, want 600", fi.Mode().Perm())
	}
}
