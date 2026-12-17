package main

// statecap23 r272: cmd/orion's acquireInstanceLock is the sync-copy
// of cmd/oriond's; oriond refused symlinked/FIFO oriond.lock since
// statecap22, this copy still flocked through the plant — splitting
// single-poller identity. Refuse, never as errAlreadyRunning.

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

func TestStatecap23InstanceLockSymlinkRefused(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "elsewhere")
	if err := os.WriteFile(target, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(dir, "oriond.lock")); err != nil {
		t.Fatal(err)
	}
	f, err := acquireInstanceLock(dir)
	if err == nil {
		_ = f.Close()
		t.Fatal("symlinked oriond.lock was flocked through, want refusal")
	}
	if errors.Is(err, errAlreadyRunning) {
		t.Fatalf("plant misreported as already-running: %v", err)
	}
}

func TestStatecap23InstanceLockFIFORefused(t *testing.T) {
	dir := t.TempDir()
	if err := syscall.Mkfifo(filepath.Join(dir, "oriond.lock"), 0o600); err != nil {
		t.Fatal(err)
	}
	f, err := acquireInstanceLock(dir)
	if err == nil {
		_ = f.Close()
		t.Fatal("FIFO oriond.lock was flocked, want refusal")
	}
	if errors.Is(err, errAlreadyRunning) {
		t.Fatalf("plant misreported as already-running: %v", err)
	}
}
