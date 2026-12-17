package session

// statecap15 r263: sessions/current.json read must be bounded
// (cap 4KiB, regular-file only, FIFO must not block); missing ->
// ("",nil), corrupt/over-cap -> error, file untouched.

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestStatecap15ReadCurrentOverCapRefused(t *testing.T) {
	root := t.TempDir()
	dir := SessionsDir(root)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, currentFileName)
	big := `{"session_id":"20261217-120000-abcd1234"}` + strings.Repeat(" ", 4<<10)
	if err := os.WriteFile(path, []byte(big), 0o600); err != nil {
		t.Fatal(err)
	}
	if id, err := ReadCurrent(root); err == nil {
		t.Fatalf("over-cap current pointer loaded as %q without error", id)
	}
	after, err := os.ReadFile(path)
	if err != nil || string(after) != big {
		t.Fatalf("file changed: err=%v identical=%v", err, string(after) == big)
	}
}

func TestStatecap15ReadCurrentFIFODoesNotBlock(t *testing.T) {
	root := t.TempDir()
	dir := SessionsDir(root)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(filepath.Join(dir, currentFileName), 0o600); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { _, err := ReadCurrent(root); done <- err }()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("FIFO current pointer loaded without error")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("ReadCurrent blocked on FIFO")
	}
}

func TestStatecap15ReadCurrentMissingValidSymlinkUnchanged(t *testing.T) {
	root := t.TempDir()
	if id, err := ReadCurrent(root); err != nil || id != "" {
		t.Fatalf("missing: %q %v", id, err)
	}
	dir := SessionsDir(root)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	real := filepath.Join(dir, "real.json")
	if err := os.WriteFile(real, []byte(`{"session_id":"20261217-120000-abcd1234"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, filepath.Join(dir, currentFileName)); err != nil {
		t.Fatal(err)
	}
	id, err := ReadCurrent(root)
	if err != nil || id != "20261217-120000-abcd1234" {
		t.Fatalf("valid via symlink: %q %v", id, err)
	}
}
