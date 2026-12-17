package room

// statecap15 r263: room <id>.json metadata read must be bounded
// (cap 1MiB, regular-file only, FIFO must not block); missing ->
// ErrNotFound, corrupt/over-cap -> error, file untouched.

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestStatecap15RoomMetaOverCapRefused(t *testing.T) {
	store := NewStore(filepath.Join(t.TempDir(), "rooms"))
	if err := store.Create(testRoom()); err != nil {
		t.Fatal(err)
	}
	path := store.metaPath("plan")
	orig, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	big := string(orig) + strings.Repeat(" ", 1<<20)
	if err := os.WriteFile(path, []byte(big), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := store.readMeta("plan"); err == nil {
		t.Fatal("over-cap room metadata loaded without error")
	}
	after, err := os.ReadFile(path)
	if err != nil || string(after) != big {
		t.Fatalf("file changed: err=%v identical=%v", err, string(after) == big)
	}
}

func TestStatecap15RoomMetaFIFODoesNotBlock(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "rooms")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	store := NewStore(dir)
	if err := syscall.Mkfifo(store.metaPath("plan"), 0o600); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { _, err := store.readMeta("plan"); done <- err }()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("FIFO room metadata loaded without error")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("readMeta blocked on FIFO")
	}
}

func TestStatecap15RoomMetaMissingValidSymlinkUnchanged(t *testing.T) {
	store := NewStore(filepath.Join(t.TempDir(), "rooms"))
	if _, err := store.readMeta("plan"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing: %v, want ErrNotFound", err)
	}
	if err := store.Create(testRoom()); err != nil {
		t.Fatal(err)
	}
	path := store.metaPath("plan")
	real := filepath.Join(store.dir, "real.json")
	if err := os.Rename(path, real); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, path); err != nil {
		t.Fatal(err)
	}
	r, err := store.readMeta("plan")
	if err != nil || r.ID != "plan" || len(r.Members) != 3 {
		t.Fatalf("valid via symlink: %+v %v", r, err)
	}
}
