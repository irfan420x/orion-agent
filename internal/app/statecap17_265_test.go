package app

// statecap17 r265: bounded trigger-state read in review_loop.go
// ensureReviewLoop. Plain os.ReadFile blocked forever on a FIFO
// at review/trigger-state.json and loaded an arbitrarily large
// file whole. Over-cap/non-regular must be refused (never
// truncated), mapping onto the existing read-error leg (trigger
// disabled + broken, file left untouched); missing, valid and
// symlink-to-regular semantics are pinned unchanged.

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func sc17TriggerPath(dir string) string {
	return filepath.Join(dir, "review", "trigger-state.json")
}

func TestStatecap17TriggerStateOverCapRefused(t *testing.T) {
	a, _, dir := reviewTestApp(t, true)
	if err := os.WriteFile(sc17TriggerPath(dir),
		[]byte(strings.Repeat("x", (16<<20)+1)), 0o600); err != nil {
		t.Fatal(err)
	}
	if loop := a.ensureReviewLoop(); loop != nil || !a.reviewLoopBroken {
		t.Fatalf("over-cap trigger state must disable loop: loop=%v broken=%v", loop, a.reviewLoopBroken)
	}
}

func TestStatecap17TriggerStateFIFORefused(t *testing.T) {
	a, _, dir := reviewTestApp(t, true)
	if err := syscall.Mkfifo(sc17TriggerPath(dir), 0o600); err != nil {
		t.Fatal(err)
	}
	done := make(chan *reviewLoop, 1)
	go func() { done <- a.ensureReviewLoop() }()
	select {
	case loop := <-done:
		if loop != nil || !a.reviewLoopBroken {
			t.Fatalf("FIFO trigger state must disable loop: loop=%v broken=%v", loop, a.reviewLoopBroken)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("ensureReviewLoop blocked >5s on FIFO trigger state")
	}
}

func TestStatecap17TriggerStateMissingValidSymlinkPinned(t *testing.T) {
	a, _, dir := reviewTestApp(t, true)
	if loop := a.ensureReviewLoop(); loop == nil {
		t.Fatal("missing trigger state must start fresh")
	}
	// Valid state via symlink-to-regular stays followed.
	a2, _, dir2 := reviewTestApp(t, true)
	real := filepath.Join(dir2, "real-trigger.json")
	if err := os.WriteFile(real,
		[]byte(`{"reviewed":{"root/sess":3},"delivered":["rev-x"]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, sc17TriggerPath(dir2)); err != nil {
		t.Fatal(err)
	}
	loop := a2.ensureReviewLoop()
	if loop == nil || loop.state.Reviewed["root/sess"] != 3 || !loop.state.deliveredSet["rev-x"] {
		t.Fatalf("symlinked valid trigger state must load: %+v", loop)
	}
	_ = dir
}
