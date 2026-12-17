package hooks

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// statecap36 r285: hook entry scan + loadErrs bound. Loaded hooks
// were capped 32/event but every excess/bad entry appended its
// own error string, unbounded. Scan caps at 1024 sorted
// entries/event with one summary error for the excess.
func TestStatecap36HookScanBoundedLoadErrs(t *testing.T) {
	dir := t.TempDir()
	d := filepath.Join(dir, "hooks", string(EventPreToolUse))
	if err := os.MkdirAll(d, 0o700); err != nil {
		t.Fatal(err)
	}
	// 2000 non-executable entries: each would be a load error.
	for i := 0; i < 2000; i++ {
		p := filepath.Join(d, fmt.Sprintf("h%04d.sh", i))
		if err := os.WriteFile(p, []byte("#!/bin/sh\nexit 0\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	b := NewBus(dir)
	errs := b.LoadErrors()
	// 1024 scanned errors + 1 summary, never 2000.
	if len(errs) > 1025 {
		t.Fatalf("LoadErrors = %d, want <= 1025 (1024 scanned + 1 summary)", len(errs))
	}
	found := false
	for _, e := range errs {
		if strings.Contains(e.Error(), "not scanned") {
			found = true
		}
	}
	if !found {
		t.Error("no summary error naming the unscanned excess")
	}
	if got := b.Count(EventPreToolUse); got != 0 {
		t.Errorf("loaded %d hooks, want 0 (none executable)", got)
	}
}

func TestStatecap36HookInnocentPreserved(t *testing.T) {
	dir := t.TempDir()
	writeHook(t, dir, EventPreToolUse, "allow.sh", "exit 0")
	b := NewBus(dir)
	if got := b.Count(EventPreToolUse); got != 1 {
		t.Fatalf("loaded %d hooks, want 1 (errs %v)", got, b.LoadErrors())
	}
	if len(b.LoadErrors()) != 0 {
		t.Errorf("LoadErrors = %v, want none", b.LoadErrors())
	}
}
