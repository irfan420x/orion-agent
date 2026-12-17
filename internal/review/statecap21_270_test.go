package review

import (
	"syscall"
	"testing"
	"time"
)

// statecap21 r270: AppendLog must refuse a FIFO at the review log
// path instead of blocking forever on the O_WRONLY append open
// (under s.mu, wedging the store).
func TestStatecap21ReviewAppendLogFIFONoBlock(t *testing.T) {
	s, err := NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(s.logPath, 0o600); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- s.AppendLog(LogEntry{Event: "run"}) }()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("AppendLog on FIFO review log: want error, got nil")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("AppendLog blocked on FIFO review log")
	}
}
