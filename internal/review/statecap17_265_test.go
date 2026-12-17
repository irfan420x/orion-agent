package review

// statecap17 r265: bounded proposal reads in store.go listLocked.
// Plain os.ReadFile blocked forever on a FIFO *.json in the
// proposals dir (wedging List/Get/Add under the decision lock)
// and loaded an arbitrarily large proposal whole. Over-cap and
// non-regular files must be refused (never truncated), mapping
// onto the existing read-error leg; valid and symlink-to-regular
// semantics are pinned unchanged.

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func sc17NoHang(t *testing.T, what string, fn func() error) error {
	t.Helper()
	done := make(chan error, 1)
	go func() { done <- fn() }()
	select {
	case err := <-done:
		return err
	case <-time.After(5 * time.Second):
		t.Fatalf("%s blocked >5s (FIFO read not refused)", what)
		return nil
	}
}

func TestStatecap17ProposalOverCapRefused(t *testing.T) {
	s, err := NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(s.proposalsDir, "rev-big.json"),
		[]byte(strings.Repeat("x", (1<<20)+1)), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err = s.List("")
	if err == nil || !strings.Contains(err.Error(), "byte cap") {
		t.Fatalf("over-cap proposal: err=%v, want byte-cap refusal", err)
	}
}

func TestStatecap17ProposalFIFORefused(t *testing.T) {
	s, err := NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(filepath.Join(s.proposalsDir, "rev-pipe.json"), 0o600); err != nil {
		t.Fatal(err)
	}
	err = sc17NoHang(t, "List proposal FIFO", func() error {
		_, err := s.List("")
		return err
	})
	if err == nil || !strings.Contains(err.Error(), "not a regular file") {
		t.Fatalf("FIFO proposal: err=%v, want non-regular refusal", err)
	}
}

func TestStatecap17ProposalValidAndSymlinkPinned(t *testing.T) {
	s, err := NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	stored, _, err := s.Add(Proposal{
		Kind: KindMemory, Title: "t", Body: "body", MemoryType: "user",
	})
	if err != nil {
		t.Fatal(err)
	}
	all, err := s.List("")
	if err != nil || len(all) != 1 || all[0].ID != stored.ID {
		t.Fatalf("valid proposal must list: all=%v err=%v", all, err)
	}
	// Symlink-to-regular proposal stays followed (current behaviour).
	path := filepath.Join(s.proposalsDir, stored.ID+".json")
	real := filepath.Join(s.proposalsDir, "real-copy.txt")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(real, data, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, path); err != nil {
		t.Fatal(err)
	}
	all, err = s.List("")
	if err != nil || len(all) != 1 || all[0].ID != stored.ID {
		t.Fatalf("symlinked proposal must list: all=%v err=%v", all, err)
	}
}
