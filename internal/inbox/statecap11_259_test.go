package inbox

// statecap11 r259: inbox.json load must be bounded (cap 8MiB,
// regular-file only, FIFO must not block) while missing/corrupt
// semantics stay: missing -> nil,nil; corrupt/over-cap -> error.

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestStatecap11InboxOverCapRefused(t *testing.T) {
	dir := t.TempDir()
	big := `[{"update_id":1,"kind":"text","text":"` + strings.Repeat("a", 8<<20) + `","received_at":"2026-12-17T00:00:00Z","status":"queued"}]`
	if err := os.WriteFile(filepath.Join(dir, "inbox.json"), []byte(big), 0o600); err != nil {
		t.Fatal(err)
	}
	items, err := NewAt(dir).Load()
	if err == nil {
		t.Fatalf("over-cap inbox loaded %d items, want error", len(items))
	}
}

func TestStatecap11InboxFIFODoesNotBlock(t *testing.T) {
	dir := t.TempDir()
	if err := syscall.Mkfifo(filepath.Join(dir, "inbox.json"), 0o600); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { _, err := NewAt(dir).Load(); done <- err }()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("FIFO inbox loaded without error")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Load blocked on FIFO")
	}
}

func TestStatecap11InboxMissingAndValidUnchanged(t *testing.T) {
	dir := t.TempDir()
	items, err := NewAt(dir).Load()
	if err != nil || items != nil {
		t.Fatalf("missing: items=%v err=%v", items, err)
	}
	s := NewAt(dir)
	if _, err := s.Append(Item{UpdateID: 7, Kind: KindText, Text: "hi", Status: StatusQueued}); err != nil {
		t.Fatal(err)
	}
	items, err = s.Load()
	if err != nil || len(items) != 1 || items[0].Text != "hi" {
		t.Fatalf("valid: items=%v err=%v", items, err)
	}
}
