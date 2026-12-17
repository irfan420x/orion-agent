package subagent

// statecap12 r260: subagent-state.json loads (readDiskState +
// loadPersistedState via NewManagerWithStore) must be bounded
// (cap 32MiB, regular-file only, FIFO must not block);
// missing/empty -> empty base, corrupt/over-cap -> refusal.

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestStatecap12SubagentStateOverCapRefused(t *testing.T) {
	path := filepath.Join(t.TempDir(), subagentStateFileName)
	big := `{"version":1,"tasks":[],"pad":"` + strings.Repeat("a", 32<<20) + `"}`
	if err := os.WriteFile(path, []byte(big), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := readDiskState(path); err == nil {
		t.Fatal("over-cap subagent state loaded without error")
	}
}

func TestStatecap12SubagentStateFIFODoesNotBlock(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, subagentStateFileName)
	if err := syscall.Mkfifo(path, 0o600); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { _, err := readDiskState(path); done <- err }()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("FIFO subagent state loaded without error")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("readDiskState blocked on FIFO")
	}
	// loadPersistedState leg: construction must not block either.
	doneMgr := make(chan struct{}, 1)
	go func() { _ = NewManagerWithStore(1, dir); doneMgr <- struct{}{} }()
	select {
	case <-doneMgr:
	case <-time.After(5 * time.Second):
		t.Fatal("NewManagerWithStore blocked on FIFO state file")
	}
}

func TestStatecap12SubagentStateMissingAndValidUnchanged(t *testing.T) {
	path := filepath.Join(t.TempDir(), subagentStateFileName)
	st, err := readDiskState(path)
	if err != nil || st.Version != persistedStateVersion {
		t.Fatalf("missing: st=%+v err=%v", st, err)
	}
	valid := `{"version":1,"dead_letter_tokens":5,"tasks":[]}`
	if err := os.WriteFile(path, []byte(valid), 0o600); err != nil {
		t.Fatal(err)
	}
	st, err = readDiskState(path)
	if err != nil || st.DeadLetterTokens != 5 {
		t.Fatalf("valid: st=%+v err=%v", st, err)
	}
}
