package tools

// statecap22 r271: symlinked/FIFO planning lock refused, never
// flocked through; innocent lock unchanged.

import (
	"context"
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

func TestStatecap22PlanningSymlinkLockRefused(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "elsewhere")
	if err := os.WriteFile(target, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(dir, "todos.json.lock")); err != nil {
		t.Fatal(err)
	}
	s := &PlanningStore{dataDir: dir}
	release, err := s.lockState(context.Background(), dir, "todos.json")
	if err == nil {
		release()
		t.Fatal("symlinked planning lock was flocked through, want refusal")
	}
}

func TestStatecap22PlanningFIFOLockRefused(t *testing.T) {
	dir := t.TempDir()
	lock := filepath.Join(dir, "todos.json.lock")
	if err := syscall.Mkfifo(lock, 0o600); err != nil {
		t.Fatal(err)
	}
	s := &PlanningStore{dataDir: dir}
	release, err := s.lockState(context.Background(), dir, "todos.json")
	if err == nil {
		release()
		t.Fatal("FIFO planning lock was flocked, want refusal")
	}
	if err := os.Remove(lock); err != nil {
		t.Fatal(err)
	}
	release, err = s.lockState(context.Background(), dir, "todos.json")
	if err != nil {
		t.Fatalf("lock after plant removed: %v", err)
	}
	release()
}
