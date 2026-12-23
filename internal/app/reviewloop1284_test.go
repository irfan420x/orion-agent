package app

// reviewloop1284: trigger-state saver/read symlink-dir
// containment. saveStateLocked used os.CreateTemp(dir)+Rename
// into <dataDir>/review with no Lstat check, and the
// ensureReviewLoop read followed a symlinked dir — a planted or
// post-open-swapped review symlink redirected trigger-state.json
// outside the intended dir (same class as reviewsave1283).

import (
	"os"
	"path/filepath"
	"testing"
)

func newTriggerLoop1284(statePath string) *reviewLoop {
	l := &reviewLoop{statePath: statePath, claimed: map[string]bool{}}
	l.state.Reviewed = map[string]int{"root/sess": 3}
	l.state.deliveredSet = map[string]bool{}
	return l
}

func TestReviewLoop1284SaveRefusesSymlinkedReviewDir(t *testing.T) {
	dataDir := t.TempDir()
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(dataDir, "review")); err != nil {
		t.Fatal(err)
	}
	l := newTriggerLoop1284(filepath.Join(dataDir, "review", "trigger-state.json"))
	if err := l.saveStateLocked(); err == nil {
		t.Fatal("save through symlinked review dir succeeded, want refusal")
	}
	if _, err := os.Stat(filepath.Join(outside, "trigger-state.json")); !os.IsNotExist(err) {
		t.Fatalf("state landed outside intended dir: stat err = %v", err)
	}
}

func TestReviewLoop1284ReadRefusesSymlinkedReviewDir(t *testing.T) {
	a, _, dir := reviewTestApp(t, true)
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "trigger-state.json"),
		[]byte(`{"reviewed":{"root/sess":3}}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	// Swap the real review dir (created by the ledger wiring)
	// for a symlink after open.
	if err := os.RemoveAll(filepath.Join(dir, "review")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(dir, "review")); err != nil {
		t.Fatal(err)
	}
	if loop := a.ensureReviewLoop(); loop != nil {
		t.Fatal("ensureReviewLoop loaded state through symlinked review dir, want nil (fail-closed)")
	}
	if !a.reviewLoopBroken {
		t.Fatal("reviewLoopBroken = false, want true after refused read")
	}
}

func TestReviewLoop1284SaveReplacesSymlinkedTargetFile(t *testing.T) {
	dataDir := t.TempDir()
	reviewDir := filepath.Join(dataDir, "review")
	if err := os.MkdirAll(reviewDir, 0o700); err != nil {
		t.Fatal(err)
	}
	outside := t.TempDir()
	victim := filepath.Join(outside, "victim.json")
	if err := os.WriteFile(victim, []byte("original\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	statePath := filepath.Join(reviewDir, "trigger-state.json")
	if err := os.Symlink(victim, statePath); err != nil {
		t.Fatal(err)
	}
	l := newTriggerLoop1284(statePath)
	if err := l.saveStateLocked(); err != nil {
		t.Fatalf("save over symlinked target file: %v", err)
	}
	data, err := os.ReadFile(victim)
	if err != nil || string(data) != "original\n" {
		t.Fatalf("outside target followed/overwritten: %q err=%v", data, err)
	}
	info, err := os.Lstat(statePath)
	if err != nil || !info.Mode().IsRegular() {
		t.Fatalf("state path not a regular file after save: %v %v", info, err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("state perm = %o, want 600", info.Mode().Perm())
	}
}

func TestReviewLoop1284SymlinkedAncestorAllowed(t *testing.T) {
	real := t.TempDir()
	if err := os.MkdirAll(filepath.Join(real, "review"), 0o700); err != nil {
		t.Fatal(err)
	}
	linkParent := t.TempDir()
	linked := filepath.Join(linkParent, "data")
	if err := os.Symlink(real, linked); err != nil {
		t.Fatal(err)
	}
	l := newTriggerLoop1284(filepath.Join(linked, "review", "trigger-state.json"))
	if err := l.saveStateLocked(); err != nil {
		t.Fatalf("save under symlinked ancestor (dataDir) refused: %v", err)
	}
	if _, err := os.Stat(filepath.Join(real, "review", "trigger-state.json")); err != nil {
		t.Fatalf("state not written through ancestor link: %v", err)
	}
}
