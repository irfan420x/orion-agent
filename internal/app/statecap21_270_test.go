package app

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

// statecap21 r270: a FIFO planted at the subagent ledger path must
// not block appendSubagentLedger forever (O_WRONLY open, no
// reader), and a symlink plant must not redirect the append.
func TestStatecap21LedgerFIFONoBlock(t *testing.T) {
	dir := t.TempDir()
	if err := syscall.Mkfifo(filepath.Join(dir, subagentLedgerFile), 0o600); err != nil {
		t.Fatal(err)
	}
	a := &App{}
	done := make(chan struct{})
	go func() {
		defer close(done)
		a.appendSubagentLedger(&chatSession{dir: dir}, 1, "task", 10)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("appendSubagentLedger blocked on FIFO ledger")
	}
}

func TestStatecap21LedgerSymlinkRefused(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "target.jsonl")
	if err := os.WriteFile(target, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(dir, subagentLedgerFile)); err != nil {
		t.Fatal(err)
	}
	a := &App{}
	a.appendSubagentLedger(&chatSession{dir: dir}, 1, "task", 10)
	raw, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	if len(raw) != 0 {
		t.Fatalf("ledger append wrote through symlink: %q", raw)
	}
}
