package messaging

// statecap12 r260: sessions.json load must be bounded (cap 4MiB,
// regular-file only, FIFO must not block); missing -> defaults,
// corrupt/over-cap -> sticky LoadError, file untouched.

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestStatecap12SessionsOverCapRefused(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "sessions.json")
	big := `{"version":1,"sessions":{},"pad":"` + strings.Repeat("a", 4<<20) + `"}`
	if err := os.WriteFile(path, []byte(big), 0o600); err != nil {
		t.Fatal(err)
	}
	s := NewSessionStore(path, true)
	if s.LoadError() == nil {
		t.Fatal("over-cap sessions loaded without error")
	}
	after, err := os.ReadFile(path)
	if err != nil || string(after) != big {
		t.Fatalf("file changed: err=%v identical=%v", err, string(after) == big)
	}
}

func TestStatecap12SessionsFIFODoesNotBlock(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "sessions.json")
	if err := syscall.Mkfifo(path, 0o600); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- NewSessionStore(path, true).LoadError() }()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("FIFO sessions loaded without error")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("NewSessionStore blocked on FIFO")
	}
}

func TestStatecap12SessionsMissingValidSymlinkUnchanged(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "sessions.json")
	if err := NewSessionStore(path, true).LoadError(); err != nil {
		t.Fatalf("missing: %v", err)
	}
	valid := `{"version":1,"sessions":{"7":{"chat_id":7,"title":"hi","footer_enabled":true,"total_tokens":3,"turns":1}}}`
	real := filepath.Join(dir, "real.json")
	if err := os.WriteFile(real, []byte(valid), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, path); err != nil {
		t.Fatal(err)
	}
	s := NewSessionStore(path, true)
	if err := s.LoadError(); err != nil {
		t.Fatalf("symlink-to-regular: %v", err)
	}
	if got := s.Get(7); got.Title != "hi" || got.TotalTokens != 3 {
		t.Fatalf("valid via symlink: %+v", got)
	}
}
