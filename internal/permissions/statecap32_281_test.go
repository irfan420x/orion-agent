package permissions

// statecap32 r281: loadOrCreateKey Lstat-removed a non-regular key
// path, then opened O_RDWR|O_NOFOLLOW with no fd regular check and
// chmodded + ReadAll'd the fd. A regular->FIFO swap between Lstat
// and open chmodded the plant and blocked ReadAll forever (RDWR
// FIFO: self is writer, no EOF; O_NONBLOCK alone does not help —
// Go's poller waits). openPendingCardKey must refuse non-regular
// fds promptly, unchmodded; planted-FIFO and valid-key semantics
// through NewPendingCardStore are pinned unchanged.

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

func TestStatecap32PendingCardKeyFIFORefused(t *testing.T) {
	kp := filepath.Join(t.TempDir(), "pending.json.key")
	if err := syscall.Mkfifo(kp, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(kp, 0o644); err != nil { // defeat umask
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		f, err := openPendingCardKey(kp)
		if err == nil {
			f.Close()
		}
		done <- err
	}()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("openPendingCardKey(FIFO) = nil, want refusal")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("openPendingCardKey(FIFO) blocked")
	}
	fi, err := os.Stat(kp)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o644 {
		t.Fatalf("FIFO mode = %o, want 644 untouched", fi.Mode().Perm())
	}
}

func TestStatecap32PendingCardKeyPlantAndReuse(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "pending.json")
	if err := syscall.Mkfifo(path+".key", 0o644); err != nil {
		t.Fatal(err)
	}
	done := make(chan *PendingCardStore, 1)
	go func() { done <- NewPendingCardStore(path) }()
	var s *PendingCardStore
	select {
	case s = <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("NewPendingCardStore with FIFO key plant blocked")
	}
	fi, err := os.Stat(path + ".key")
	if err != nil {
		t.Fatal(err)
	}
	if !fi.Mode().IsRegular() || fi.Mode().Perm() != 0o600 {
		t.Fatalf("key after plant = %v %o, want regular 600", fi.Mode(), fi.Mode().Perm())
	}
	card := PendingCard{Kind: "approval", ID: "sc32", ChatID: 7, SenderID: 9,
		Tool: "shell_exec", Summary: "ls", CreatedAt: time.Now(),
		ExpiresAt: time.Now().Add(time.Hour)}
	if err := s.Put(card); err != nil {
		t.Fatal(err)
	}
	// Reopen: same key reused, card MAC verifies.
	s2 := NewPendingCardStore(path)
	if _, ok := s2.Get("sc32"); !ok {
		t.Fatal("card not restored after reopen; key not reused")
	}
}
