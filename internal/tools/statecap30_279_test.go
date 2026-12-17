package tools

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// statecap30 r279: bindFile / copyPortalCapture used plain
// os.Open after EvalSymlinks/Stat — a FIFO swapped in blocked
// forever before the regular/size checks. Refuse promptly;
// regular + portal symlink-to-regular keep working.

func TestBindFileFIFORefused30(t *testing.T) {
	dir := t.TempDir()
	fifo := filepath.Join(dir, "script.sh")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Fatal(err)
	}
	r := scriptResolver{}
	done := make(chan error, 1)
	go func() { _, err := r.bindFile("script", fifo, "shell", true); done <- err }()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("bindFile(FIFO) = nil, want refusal")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("bindFile(FIFO) blocked")
	}
	real := filepath.Join(dir, "real.sh")
	if err := os.WriteFile(real, []byte("echo hi\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	entry, err := r.bindFile("script", real, "shell", true)
	if err != nil || !entry.Bound || entry.Size != 8 || entry.Hash == "" {
		t.Fatalf("bindFile(regular) = %+v, %v", entry, err)
	}
}

func TestCopyPortalCaptureFIFORefused30(t *testing.T) {
	dir := t.TempDir()
	fifo := filepath.Join(dir, "shot.png")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Fatal(err)
	}
	tool := &screenshotTool{homeDir: func() (string, error) { return dir, nil }}
	raw := filepath.Join(dir, "raw.png")
	done := make(chan error, 1)
	go func() { done <- tool.copyPortalCapture("file://"+fifo, raw) }()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("copyPortalCapture(FIFO) = nil, want refusal")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("copyPortalCapture(FIFO) blocked")
	}
	if _, err := os.Lstat(raw); !os.IsNotExist(err) {
		t.Fatalf("raw after FIFO refusal: err = %v, want not-exist", err)
	}
	real := filepath.Join(dir, "real.png")
	if err := os.WriteFile(real, []byte(strings.Repeat("p", 64)), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link.png")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	if err := tool.copyPortalCapture("file://"+link, raw); err != nil {
		t.Fatalf("copyPortalCapture(symlink->regular): %v", err)
	}
	data, err := os.ReadFile(raw)
	if err != nil || len(data) != 64 {
		t.Fatalf("raw = %d bytes, %v", len(data), err)
	}
}
