package main

// statecap22 r271: symlinked/FIFO oriond.lock refused (not
// errAlreadyRunning — a plant is not a second instance), never
// flocked through; innocent lock unchanged.

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

func TestStatecap22InstanceSymlinkLockRefused(t *testing.T) {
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
		t.Fatalf("plant reported as already-running: %v", err)
	}
}

func TestStatecap22InstanceFIFOLockRefused(t *testing.T) {
	dir := t.TempDir()
	lock := filepath.Join(dir, "oriond.lock")
	if err := syscall.Mkfifo(lock, 0o600); err != nil {
		t.Fatal(err)
	}
	f, err := acquireInstanceLock(dir)
	if err == nil {
		_ = f.Close()
		t.Fatal("FIFO oriond.lock was flocked, want refusal")
	}
	if errors.Is(err, errAlreadyRunning) {
		t.Fatalf("plant reported as already-running: %v", err)
	}
	if err := os.Remove(lock); err != nil {
		t.Fatal(err)
	}
	f, err = acquireInstanceLock(dir)
	if err != nil {
		t.Fatalf("lock after plant removed: %v", err)
	}
	_ = f.Close()
}
