package inbox

// statecap22 r271: symlinked/FIFO inbox.lock refused, never
// flocked through; innocent lock unchanged.

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

func TestStatecap22InboxSymlinkLockRefused(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "elsewhere")
	if err := os.WriteFile(target, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(dir, "inbox.lock")); err != nil {
		t.Fatal(err)
	}
	release, err := NewAt(dir).lock()
	if err == nil {
		release()
		t.Fatal("symlinked inbox.lock was flocked through, want refusal")
	}
}

func TestStatecap22InboxFIFOLockRefused(t *testing.T) {
	dir := t.TempDir()
	if err := syscall.Mkfifo(filepath.Join(dir, "inbox.lock"), 0o600); err != nil {
		t.Fatal(err)
	}
	release, err := NewAt(dir).lock()
	if err == nil {
		release()
		t.Fatal("FIFO inbox.lock was flocked, want refusal")
	}
	// Innocent path still locks after plant removal.
	if err := os.Remove(filepath.Join(dir, "inbox.lock")); err != nil {
		t.Fatal(err)
	}
	release, err = NewAt(dir).lock()
	if err != nil {
		t.Fatalf("lock after plant removed: %v", err)
	}
	release()
}
