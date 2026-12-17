package room

// statecap25 r274: readTranscript plain os.Open blocked forever
// on a writer-less FIFO at <id>.jsonl. Refuse non-regular into
// the existing read-error leg; symlink-to-regular preserved
// (metadata follow-variant precedent, statecap15).

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

func TestStatecap25RoomTranscriptFIFORefused(t *testing.T) {
	store := NewStore(filepath.Join(t.TempDir(), "rooms"))
	if err := store.Create(testRoom()); err != nil {
		t.Fatal(err)
	}
	path := store.logPath("plan")
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(path, 0o600); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { _, _, err := store.Get("plan"); done <- err }()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("FIFO room transcript loaded without error")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Get blocked on FIFO room transcript")
	}
}

func TestStatecap25RoomTranscriptSymlinkRegularPreserved(t *testing.T) {
	store := NewStore(filepath.Join(t.TempDir(), "rooms"))
	if err := store.Create(testRoom()); err != nil {
		t.Fatal(err)
	}
	path := store.logPath("plan")
	real := filepath.Join(store.dir, "real.jsonl")
	if err := os.Rename(path, real); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, path); err != nil {
		t.Fatal(err)
	}
	r, msgs, err := store.Get("plan")
	if err != nil || r.ID != "plan" || len(msgs) != 0 {
		t.Fatalf("valid via symlink: %+v msgs=%d err=%v", r, len(msgs), err)
	}
}
