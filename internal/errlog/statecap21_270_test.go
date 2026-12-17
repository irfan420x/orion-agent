package errlog

import (
	"syscall"
	"testing"
	"time"
)

// statecap21 r270: Open must refuse a FIFO at the log path instead
// of blocking forever on the O_WRONLY open (the post-open regular
// check existed but was unreachable without a reader).
func TestStatecap21ErrlogOpenFIFONoBlock(t *testing.T) {
	dir := t.TempDir()
	if err := syscall.Mkfifo(Path(dir), 0o600); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		l, err := Open(dir, Options{})
		if l != nil {
			_ = l.Close()
		}
		done <- err
	}()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("Open on FIFO errlog: want error, got nil")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Open blocked on FIFO errlog")
	}
}
