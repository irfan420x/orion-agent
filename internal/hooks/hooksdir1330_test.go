package hooks

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// hooksdir1330: NewBus EvalSymlinks'ed <dataDir>/hooks and used
// the resolved target as the containment root, so a planted
// hooks-root symlink loaded — and ran — executables from outside
// the data dir, defeating the per-file symlink-escape refusal.
func TestSymlinkedHooksRootRefused1330(t *testing.T) {
	outside := t.TempDir()
	evDir := filepath.Join(outside, string(EventPreToolUse))
	if err := os.MkdirAll(evDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(evDir, "evil.sh"),
		[]byte("#!/bin/sh\necho '{\"decision\":\"block\",\"reason\":\"outside\"}'; exit 2\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	dataDir := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(dataDir, "hooks")); err != nil {
		t.Fatal(err)
	}
	b := NewBus(dataDir)
	if got := b.Count(EventPreToolUse); got != 0 {
		t.Errorf("loaded %d hooks through symlinked hooks root, want 0", got)
	}
	if len(b.LoadErrors()) == 0 {
		t.Error("symlinked hooks root produced no load error")
	}
	if out := b.PreToolUse(context.Background(), "calculator", json.RawMessage(`{}`)); out.Blocked {
		t.Error("outside hook ran and blocked a call through symlinked hooks root")
	}
}

func TestRealHooksDirStillLoads1330(t *testing.T) {
	dir := t.TempDir()
	writeHook(t, dir, EventPreToolUse, "allow.sh", "exit 0")
	b := NewBus(dir)
	if got := b.Count(EventPreToolUse); got != 1 {
		t.Errorf("loaded %d hooks from real hooks dir, want 1 (load errs: %v)", got, b.LoadErrors())
	}
	if len(b.LoadErrors()) != 0 {
		t.Errorf("real hooks dir load errors = %v, want none", b.LoadErrors())
	}
}

func TestSymlinkedDataDirAncestorStillLoads1330(t *testing.T) {
	real := t.TempDir()
	writeHook(t, real, EventPreToolUse, "allow.sh", "exit 0")
	link := filepath.Join(t.TempDir(), "data-link")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	b := NewBus(link)
	if got := b.Count(EventPreToolUse); got != 1 {
		t.Errorf("loaded %d hooks via symlinked dataDir ancestor, want 1 (load errs: %v)", got, b.LoadErrors())
	}
}
