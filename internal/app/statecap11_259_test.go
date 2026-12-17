package app

// statecap11 r259: handoffs.json (cap 4MiB) and
// subagent-swept.json (cap 1MiB) loads bounded, regular-file
// only; missing/corrupt semantics unchanged.

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestStatecap11HandoffsOverCapRefused(t *testing.T) {
	dir := t.TempDir()
	big := `{"version":1,"handoffs":[{"task_id":"t","status":"done","summary":"` + strings.Repeat("a", 4<<20) + `","tokens":1,"at":"2026-12-17T00:00:00Z"}]}`
	if err := os.WriteFile(filepath.Join(dir, handoffFile), []byte(big), 0o600); err != nil {
		t.Fatal(err)
	}
	if recs := loadHandoffs(dir); recs != nil {
		t.Fatalf("over-cap handoffs loaded %d, want nil", len(recs))
	}
}

func TestStatecap11HandoffsFIFODoesNotBlock(t *testing.T) {
	dir := t.TempDir()
	if err := syscall.Mkfifo(filepath.Join(dir, handoffFile), 0o600); err != nil {
		t.Fatal(err)
	}
	done := make(chan []handoffRecord, 1)
	go func() { done <- loadHandoffs(dir) }()
	select {
	case recs := <-done:
		if recs != nil {
			t.Fatalf("FIFO handoffs loaded %v", recs)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("loadHandoffs blocked on FIFO")
	}
}

func TestStatecap11SweptOverCapRefused(t *testing.T) {
	dir := t.TempDir()
	big := `{"version":1,"task_ids":["` + strings.Repeat("a", 1<<20) + `"]}`
	if err := os.WriteFile(filepath.Join(dir, subagentSweptFile), []byte(big), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := loadSweptSubagents(dir); err == nil {
		t.Fatal("over-cap swept loaded without error")
	}
}

func TestStatecap11SweptFIFODoesNotBlock(t *testing.T) {
	dir := t.TempDir()
	if err := syscall.Mkfifo(filepath.Join(dir, subagentSweptFile), 0o600); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { _, _, err := loadSweptSubagents(dir); done <- err }()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("FIFO swept loaded without error")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("loadSweptSubagents blocked on FIFO")
	}
}

func TestStatecap11AppMissingAndValidUnchanged(t *testing.T) {
	dir := t.TempDir()
	if recs := loadHandoffs(dir); recs != nil {
		t.Fatalf("missing handoffs: %v", recs)
	}
	set, order, err := loadSweptSubagents(dir)
	if err != nil || len(set) != 0 || len(order) != 0 {
		t.Fatalf("missing swept: %v %v %v", set, order, err)
	}
	if err := os.WriteFile(filepath.Join(dir, subagentSweptFile), []byte(`{"version":1,"task_ids":["a","b"]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	set, order, err = loadSweptSubagents(dir)
	if err != nil || !set["a"] || len(order) != 2 {
		t.Fatalf("valid swept: %v %v %v", set, order, err)
	}
}
