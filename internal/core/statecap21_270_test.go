package core

import (
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

// statecap21 r270: Record must refuse a FIFO at <updateID>.jsonl
// instead of blocking forever on the O_WRONLY append open (under
// j.mu, wedging the journal), and must not index the record.
func TestStatecap21JournalRecordFIFONoBlock(t *testing.T) {
	dir := t.TempDir()
	j, err := NewToolJournal(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(filepath.Join(dir, "42.jsonl"), 0o600); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- j.Record(42, "tool", "{}", "ok", 0, false) }()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("Record on FIFO journal file: want error, got nil")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Record blocked on FIFO journal file")
	}
	if got := j.Records(42); len(got) != 0 {
		t.Fatalf("refused record indexed: %v", got)
	}
	// Innocent append still works.
	if err := j.Record(43, "tool", "{}", "ok", 0, false); err != nil {
		t.Fatalf("innocent Record: %v", err)
	}
}
