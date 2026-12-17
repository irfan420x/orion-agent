package review

// statecap23 r272: review flock (decision + run locks) must refuse
// a symlinked/FIFO lock file, never flock the planted inode.

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

func TestStatecap23ReviewSymlinkLockRefused(t *testing.T) {
	dir := t.TempDir()
	s, err := NewStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(dir, "elsewhere")
	if err := os.WriteFile(target, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(s.dir, "run.lock")); err != nil {
		t.Fatal(err)
	}
	unlock, ok, err := s.TryLockRun()
	if err == nil {
		if ok {
			unlock()
		}
		t.Fatal("symlinked run.lock flocked through, want refusal error")
	}
}

func TestStatecap23ReviewFIFOLockRefused(t *testing.T) {
	dir := t.TempDir()
	s, err := NewStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(filepath.Join(s.dir, "run.lock"), 0o600); err != nil {
		t.Fatal(err)
	}
	unlock, ok, err := s.TryLockRun()
	if err == nil {
		if ok {
			unlock()
		}
		t.Fatal("FIFO run.lock flocked, want refusal error")
	}
}
