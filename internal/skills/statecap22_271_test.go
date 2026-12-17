package skills

// statecap22 r271: symlinked/FIFO stats lock refused, never
// flocked through; innocent lock unchanged.

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

func TestStatecap22StatsSymlinkLockRefused(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "elsewhere")
	if err := os.WriteFile(target, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	lock := filepath.Join(dir, "stats.json.lock")
	if err := os.Symlink(target, lock); err != nil {
		t.Fatal(err)
	}
	release, err := acquireStatsLock(lock)
	if err == nil {
		release()
		t.Fatal("symlinked stats lock was flocked through, want refusal")
	}
}

func TestStatecap22StatsFIFOLockRefused(t *testing.T) {
	dir := t.TempDir()
	lock := filepath.Join(dir, "stats.json.lock")
	if err := syscall.Mkfifo(lock, 0o600); err != nil {
		t.Fatal(err)
	}
	release, err := acquireStatsLock(lock)
	if err == nil {
		release()
		t.Fatal("FIFO stats lock was flocked, want refusal")
	}
	if err := os.Remove(lock); err != nil {
		t.Fatal(err)
	}
	release, err = acquireStatsLock(lock)
	if err != nil {
		t.Fatalf("lock after plant removed: %v", err)
	}
	release()
}
