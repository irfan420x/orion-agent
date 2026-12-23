package sandbox

import (
	"os"
	"path/filepath"
	"testing"
)

// pspath1255: findBwrap's PATH leg was already covered
// (LookPath + system fallback, relative entries rejected), but
// the fallback accepted any Stat success — a non-executable
// file or directory at /usr/bin/bwrap made BwrapAvailable
// claim bwrap present. Fallback must be executable regular
// file only (ctlpath1253 shape).
func TestFindBwrap1255ExecRegularFallback(t *testing.T) {
	dir := t.TempDir()
	nonExec := filepath.Join(dir, "bwrap-nonexec")
	if err := os.WriteFile(nonExec, []byte("not a binary"), 0o644); err != nil {
		t.Fatal(err)
	}
	subDir := filepath.Join(dir, "bwrap-dir")
	if err := os.Mkdir(subDir, 0o755); err != nil {
		t.Fatal(err)
	}
	execFake := filepath.Join(dir, "bwrap")
	if err := os.WriteFile(execFake, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	oldPaths := bwrapSystemPaths1255
	defer func() { bwrapSystemPaths1255 = oldPaths }()
	t.Setenv("PATH", t.TempDir()) // restricted: no bwrap on PATH

	// Non-executable + directory candidates are skipped; the
	// executable regular file wins.
	bwrapSystemPaths1255 = []string{nonExec, subDir, execFake}
	p, err := findBwrap()
	if err != nil || p != execFake {
		t.Fatalf("findBwrap = %q, %v; want %q, nil", p, err, execFake)
	}

	// Only non-executable candidates: honest not-found, never
	// a claimed-available bwrap.
	bwrapSystemPaths1255 = []string{nonExec, subDir}
	if p, err := findBwrap(); err == nil {
		t.Fatalf("findBwrap = %q with only non-executable candidates, want error", p)
	}
}
