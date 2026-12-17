package security

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

// statecap21 r270: Append with a FIFO swapped in at the log path
// must error without blocking and without consuming a sequence
// number; restoring the original log bytes lets the next append
// land at the next seq. (Read legs already refuse the FIFO; this
// pins the append-open leg too.)
func TestStatecap21AuditAppendFIFONoBlockSeqKept(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "audit.log")
	al, err := NewAuditLog(path)
	if err != nil {
		t.Fatal(err)
	}
	e1, err := al.Append("actor", "act", "one")
	if err != nil {
		t.Fatal(err)
	}
	saved, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(path, 0o600); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := al.Append("actor", "act", "two")
		done <- err
	}()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("Append on FIFO audit log: want error, got nil")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Append blocked on FIFO audit log")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, saved, 0o600); err != nil {
		t.Fatal(err)
	}
	e2, err := al.Append("actor", "act", "two")
	if err != nil {
		t.Fatalf("Append after restore: %v", err)
	}
	if e2.Seq != e1.Seq+1 {
		t.Fatalf("seq consumed by refused append: e1=%d e2=%d", e1.Seq, e2.Seq)
	}
}
