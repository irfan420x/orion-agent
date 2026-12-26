package backup

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func f06Setup(t *testing.T) (snap, data string) {
	t.Helper()
	src := t.TempDir()
	if err := os.WriteFile(filepath.Join(src, "a.txt"), []byte("new-a"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(src, "sub"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "sub", "b.txt"), []byte("new-b"), 0o600); err != nil {
		t.Fatal(err)
	}
	snap, err := Snapshot(src, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	data = t.TempDir()
	if err := os.WriteFile(filepath.Join(data, "a.txt"), []byte("old-a"), 0o600); err != nil {
		t.Fatal(err)
	}
	return snap, data
}

func readFile(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestF06RestoreDirConflictPreflight(t *testing.T) {
	snap, data := f06Setup(t)
	// sub is a regular file: sub/b.txt destination conflicts.
	if err := os.WriteFile(filepath.Join(data, "sub"), []byte("blocker"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := Restore(snap, data); err == nil {
		t.Fatal("expected conflict refusal")
	}
	if got := readFile(t, filepath.Join(data, "a.txt")); got != "old-a" {
		t.Fatalf("a.txt changed despite preflight refusal: %q", got)
	}
}

func TestF06RestoreWriteFailureRollsBack(t *testing.T) {
	snap, data := f06Setup(t)
	if err := os.MkdirAll(filepath.Join(data, "sub"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(data, "sub", "b.txt"), []byte("old-b"), 0o600); err != nil {
		t.Fatal(err)
	}
	restoreInstallHook = func(rel string) error {
		if rel == "sub/b.txt" {
			return errors.New("injected write failure")
		}
		return nil
	}
	defer func() { restoreInstallHook = nil }()
	if err := Restore(snap, data); err == nil {
		t.Fatal("expected injected failure")
	}
	if got := readFile(t, filepath.Join(data, "a.txt")); got != "old-a" {
		t.Fatalf("a.txt not rolled back: %q", got)
	}
	if got := readFile(t, filepath.Join(data, "sub", "b.txt")); got != "old-b" {
		t.Fatalf("b.txt changed: %q", got)
	}
}

func TestF06InterruptedRestoreRecovered(t *testing.T) {
	snap, data := f06Setup(t)
	// Simulate a restore killed mid-install: a.txt already
	// replaced with new content, staging+journal left behind
	// holding the previous a.txt.
	if err := os.WriteFile(filepath.Join(data, "a.txt"), []byte("new-a"), 0o600); err != nil {
		t.Fatal(err)
	}
	stage := filepath.Join(data, restoreStagePrefix+"simulated")
	if err := os.MkdirAll(filepath.Join(stage, "old"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stage, "old", "a.txt"), []byte("old-a"), 0o600); err != nil {
		t.Fatal(err)
	}
	jdata, _ := json.Marshal(restoreJournal{State: "installing", Entries: []restoreJournalEntry{{Path: "a.txt", Existed: true, Mode: 0o600}}})
	if err := os.WriteFile(filepath.Join(stage, restoreJournalName), jdata, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := recoverInterruptedRestore(data); err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, filepath.Join(data, "a.txt")); got != "old-a" {
		t.Fatalf("interrupted restore not rolled back: %q", got)
	}
	if _, err := os.Stat(stage); !os.IsNotExist(err) {
		t.Fatal("staging dir not removed after recovery")
	}
	// A full restore afterwards installs the whole new state.
	if err := Restore(snap, data); err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, filepath.Join(data, "a.txt")); got != "new-a" {
		t.Fatalf("a.txt = %q, want new-a", got)
	}
	if got := readFile(t, filepath.Join(data, "sub", "b.txt")); got != "new-b" {
		t.Fatalf("b.txt = %q, want new-b", got)
	}
}
