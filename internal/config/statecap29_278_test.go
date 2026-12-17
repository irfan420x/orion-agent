package config

// statecap29 r278: tightenConfigPerms used Stat+os.Chmod(path):
// a FIFO plant at the config path was chmodded (no type check)
// and a swap between Stat and Chmod redirected the chmod onto a
// different inode. Fd-bound regular-only chmod; symlink-to-regular
// (dotfiles config) and best-effort swallow preserved.

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

func TestStatecap29ConfigTightenFIFORefused(t *testing.T) {
	dir := t.TempDir()
	fifo := filepath.Join(dir, "config.json")
	if err := syscall.Mkfifo(fifo, 0o644); err != nil {
		t.Skipf("mkfifo unavailable: %v", err)
	}
	if err := os.Chmod(fifo, 0o644); err != nil {
		t.Fatal(err)
	}
	tightenConfigPerms(fifo)
	if info, err := os.Stat(fifo); err != nil || info.Mode().Perm() != 0o644 {
		t.Fatalf("FIFO plant chmodded: mode=%v err=%v, want 0644 untouched", info.Mode().Perm(), err)
	}
}

func TestStatecap29ConfigTightenRegularAndSymlinkPreserved(t *testing.T) {
	dir := t.TempDir()
	real := filepath.Join(dir, "real.json")
	if err := os.WriteFile(real, []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(real, 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "config.json")
	if err := os.Symlink(real, link); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	tightenConfigPerms(link)
	if info, err := os.Stat(real); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("symlinked config not tightened: mode=%v err=%v, want 0600", info.Mode().Perm(), err)
	}
}
