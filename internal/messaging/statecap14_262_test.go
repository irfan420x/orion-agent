package messaging

// statecap14 r262: allow-all-until gateway read must be bounded
// (cap 4KiB matching the cmd/oriond restore twin, regular-file
// only, FIFO must not block); missing -> fresh window, corrupt/
// over-cap/non-regular -> fail closed, file untouched.

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestStatecap14AllowAllOverCapFailsClosed(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, AllowAllStateFileName)
	deadline := time.Now().Add(5 * time.Minute)
	big := deadline.Format(time.RFC3339Nano) + strings.Repeat(" ", 4<<10) + "\n"
	if err := os.WriteFile(path, []byte(big), 0o600); err != nil {
		t.Fatal(err)
	}
	g, err := NewTelegramGateway(testToken, WithAllowAllPersisted(10*time.Minute, dir))
	if err != nil {
		t.Fatal(err)
	}
	if g.IsChatAllowed(12345) {
		t.Fatal("over-cap allow-all state: chat allowed, want refused (fail closed)")
	}
	after, err := os.ReadFile(path)
	if err != nil || string(after) != big {
		t.Fatalf("file changed: err=%v identical=%v", err, string(after) == big)
	}
}

func TestStatecap14AllowAllFIFODoesNotBlock(t *testing.T) {
	dir := t.TempDir()
	if err := syscall.Mkfifo(filepath.Join(dir, AllowAllStateFileName), 0o600); err != nil {
		t.Fatal(err)
	}
	done := make(chan bool, 1)
	go func() {
		g, err := NewTelegramGateway(testToken, WithAllowAllPersisted(10*time.Minute, dir))
		done <- err == nil && g.IsChatAllowed(12345)
	}()
	select {
	case allowed := <-done:
		if allowed {
			t.Fatal("FIFO allow-all state: chat allowed, want refused (fail closed)")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("gateway construction blocked on FIFO allow-all state")
	}
}

func TestStatecap14AllowAllValidSymlinkUnchanged(t *testing.T) {
	dir := t.TempDir()
	real := filepath.Join(dir, "real-deadline")
	deadline := time.Now().Add(5 * time.Minute)
	if err := os.WriteFile(real, []byte(deadline.Format(time.RFC3339Nano)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, filepath.Join(dir, AllowAllStateFileName)); err != nil {
		t.Fatal(err)
	}
	g, err := NewTelegramGateway(testToken, WithAllowAllPersisted(10*time.Minute, dir))
	if err != nil {
		t.Fatal(err)
	}
	if !g.IsChatAllowed(12345) {
		t.Fatal("valid deadline via symlink: chat refused, want allowed")
	}
}
