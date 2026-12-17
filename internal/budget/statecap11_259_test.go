package budget

// statecap11 r259: budget persistence load bounded (cap 4MiB,
// regular-file only); missing/empty -> empty base, corrupt /
// over-cap -> error with file left byte-identical.

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestStatecap11BudgetOverCapRefused(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "budget.json")
	big := `{"version":1,"day":"2026-12-17","chats":{"1":{"used":1,"pad":"` + strings.Repeat("a", 4<<20) + `"}}}`
	if err := os.WriteFile(path, []byte(big), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := readBudgetFile(path); err == nil {
		t.Fatal("over-cap budget file loaded without error")
	}
	after, err := os.ReadFile(path)
	if err != nil || string(after) != big {
		t.Fatal("over-cap budget file was modified")
	}
}

func TestStatecap11BudgetFIFODoesNotBlock(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "budget.json")
	if err := syscall.Mkfifo(path, 0o600); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { _, err := readBudgetFile(path); done <- err }()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("FIFO budget file loaded without error")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("readBudgetFile blocked on FIFO")
	}
}

func TestStatecap11BudgetMissingAndValidUnchanged(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "budget.json")
	f, err := readBudgetFile(path)
	if err != nil || f.Version != 1 || len(f.Chats) != 0 {
		t.Fatalf("missing: %+v %v", f, err)
	}
	if err := os.WriteFile(path, []byte(`{"version":1,"day":"2026-12-17","chats":{}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	f, err = readBudgetFile(path)
	if err != nil || f.Day != "2026-12-17" {
		t.Fatalf("valid: %+v %v", f, err)
	}
}
