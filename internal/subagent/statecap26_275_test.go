package subagent

// statecap26 r275: dir-sync plain os.Open(dir) blocked forever
// when the state-dir path is a FIFO (planted or swap-raced
// between rename and sync). Must refuse promptly; a real
// directory must still sync.

import (
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

func TestStatecap26DirSyncFIFORefusedPromptly(t *testing.T) {
	fifo := filepath.Join(t.TempDir(), "state-dir")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- syncSubagentDir(fifo) }()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("dir-sync on FIFO returned nil, want refusal")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("dir-sync blocked on FIFO dir path")
	}
	if err := syncSubagentDir(t.TempDir()); err != nil {
		t.Fatalf("dir-sync on real directory: %v", err)
	}
}
