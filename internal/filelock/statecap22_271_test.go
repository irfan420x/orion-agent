//go:build !windows

package filelock

// statecap22 r271: a symlinked or FIFO .lock must be refused,
// never flocked through — lock identity must be the regular
// file at the lock path. Innocent regular locks unchanged.

import (
	"context"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

func TestStatecap22FilelockSymlinkLockRefused(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "elsewhere")
	if err := os.WriteFile(target, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	data := filepath.Join(dir, "store.json")
	if err := os.Symlink(target, data+".lock"); err != nil {
		t.Fatal(err)
	}
	l, err := AcquireTimeout(context.Background(), data, time.Second)
	if err == nil {
		l.Release()
		t.Fatal("symlinked lock file was flocked through, want refusal")
	}
	// Registry slot must be dropped: a retry after removing the
	// plant succeeds (no stale ErrHeldInProcess).
	if err := os.Remove(data + ".lock"); err != nil {
		t.Fatal(err)
	}
	l, err = AcquireTimeout(context.Background(), data, time.Second)
	if err != nil {
		t.Fatalf("acquire after plant removed: %v", err)
	}
	l.Release()
}

func TestStatecap22FilelockFIFOLockRefused(t *testing.T) {
	dir := t.TempDir()
	data := filepath.Join(dir, "store.json")
	if err := syscall.Mkfifo(data+".lock", 0o600); err != nil {
		t.Fatal(err)
	}
	l, err := AcquireTimeout(context.Background(), data, time.Second)
	if err == nil {
		l.Release()
		t.Fatal("FIFO lock file was flocked, want refusal")
	}
}
