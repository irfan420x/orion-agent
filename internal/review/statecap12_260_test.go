package review

// statecap12 r260: mistake-ledger load must be bounded (cap 8MiB,
// regular-file only, FIFO must not block); missing -> empty,
// corrupt/over-cap -> error, file untouched.

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func statecap12LedgerStore(t *testing.T) (*Store, string) {
	t.Helper()
	store, err := NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return store, filepath.Join(store.Dir(), "mistake-ledger.json")
}

func TestStatecap12LedgerOverCapRefused(t *testing.T) {
	store, path := statecap12LedgerStore(t)
	big := `{"version":1,"entries":{},"pad":"` + strings.Repeat("a", 8<<20) + `"}`
	if err := os.WriteFile(path, []byte(big), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := NewLedger(store); err == nil {
		t.Fatal("over-cap ledger loaded without error")
	}
	after, err := os.ReadFile(path)
	if err != nil || string(after) != big {
		t.Fatalf("file changed: err=%v identical=%v", err, string(after) == big)
	}
}

func TestStatecap12LedgerFIFODoesNotBlock(t *testing.T) {
	store, path := statecap12LedgerStore(t)
	if err := syscall.Mkfifo(path, 0o600); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { _, err := NewLedger(store); done <- err }()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("FIFO ledger loaded without error")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("NewLedger blocked on FIFO")
	}
}

func TestStatecap12LedgerMissingAndValidUnchanged(t *testing.T) {
	store, path := statecap12LedgerStore(t)
	if _, err := NewLedger(store); err != nil {
		t.Fatalf("missing: %v", err)
	}
	if err := os.WriteFile(path, []byte(`{"version":1,"entries":{}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	l, err := NewLedger(store)
	if err != nil || len(l.entries) != 0 {
		t.Fatalf("valid: entries=%v err=%v", l.entries, err)
	}
}
