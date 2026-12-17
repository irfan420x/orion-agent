package permissions

// statecap18 r266: pending-cards load + rules readDiskRules
// Lstat->Open race hardening (O_NONBLOCK + post-open regular
// check). FIFO/symlink refusal semantics pinned: no cards, rules
// error leg, nothing granted, no hang.

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

func sc18NoHang(t *testing.T, what string, fn func()) {
	t.Helper()
	done := make(chan struct{}, 1)
	go func() { fn(); done <- struct{}{} }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatalf("%s blocked >5s on FIFO", what)
	}
}

func TestStatecap18PendingCardsFIFORefused(t *testing.T) {
	path := filepath.Join(t.TempDir(), "pending.json")
	if err := syscall.Mkfifo(path, 0o600); err != nil {
		t.Fatal(err)
	}
	var s *PendingCardStore
	sc18NoHang(t, "NewPendingCardStore", func() { s = NewPendingCardStore(path) })
	if got := s.List("approval"); len(got) != 0 {
		t.Fatalf("FIFO pending cards must load none, got %v", got)
	}
}

func TestStatecap18RulesFIFORefused(t *testing.T) {
	path := filepath.Join(t.TempDir(), "permissions.json")
	if err := syscall.Mkfifo(path, 0o600); err != nil {
		t.Fatal(err)
	}
	var s *RuleStore
	sc18NoHang(t, "NewRuleStore", func() { s = NewRuleStore(path) })
	if s.LoadError() == nil {
		t.Fatal("FIFO rules file must surface LoadError")
	}
	if _, ok := s.Lookup("shell_exec"); ok {
		t.Fatal("FIFO rules file must grant nothing")
	}
}

func TestStatecap18RulesValidPinned(t *testing.T) {
	path := filepath.Join(t.TempDir(), "permissions.json")
	if err := os.WriteFile(path,
		[]byte(`{"version":2,"rules":{"shell_exec":"allow"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	s := NewRuleStore(path)
	if s.LoadError() != nil {
		t.Fatalf("valid rules must load: %v", s.LoadError())
	}
	if act, ok := s.Lookup("shell_exec"); !ok || act != ActionAllow {
		t.Fatalf("valid rule lookup: act=%v ok=%v", act, ok)
	}
}
