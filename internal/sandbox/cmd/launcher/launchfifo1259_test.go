package main

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

// launchfifo1259: the launcher resolved its command with bare
// exec.LookPath, whose findExecutable rejects only directories
// and non-executable files — an exec-bit FIFO in an early PATH
// dir passed and shadowed the real command later in PATH, so
// syscall.Exec failed (exit 127) although a usable binary
// existed (fifoexec1257/mcpfifo1258 shape). Only an executable
// regular file may resolve by bare name; a symlink to one still
// does (Stat follows it). Slash names keep LookPath semantics:
// an explicit path is the caller's choice, nothing shadows it.
func TestResolveCommandExecutableRegularOnly1259(t *testing.T) {
	early := t.TempDir()
	late := t.TempDir()
	fifo := filepath.Join(early, "fakebin1259")
	if err := syscall.Mkfifo(fifo, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(fifo, 0o755); err != nil {
		t.Fatal(err)
	}
	real := filepath.Join(late, "fakebin1259")
	if err := os.WriteFile(real, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	t.Setenv("PATH", early+":"+late)
	got, err := resolveCommand1259("fakebin1259")
	if err != nil || got != real {
		t.Errorf("FIFO-shadowed PATH = %q, %v; want %q (FIFO must not shadow the real binary)", got, err, real)
	}

	t.Setenv("PATH", early)
	if got, err := resolveCommand1259("fakebin1259"); err == nil {
		t.Errorf("FIFO-only PATH resolved %q, want not-found", got)
	}

	// Symlink to an executable regular file still resolves.
	linkDir := t.TempDir()
	link := filepath.Join(linkDir, "fakebin1259")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", linkDir)
	got, err = resolveCommand1259("fakebin1259")
	if err != nil || got != link {
		t.Errorf("symlink PATH = %q, %v; want %q", got, err, link)
	}

	// Non-executable regular file does not resolve.
	noexecDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(noexecDir, "fakebin1259"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", noexecDir)
	if got, err := resolveCommand1259("fakebin1259"); err == nil {
		t.Errorf("non-executable PATH resolved %q, want not-found", got)
	}

	// Relative PATH entries are skipped: no cwd lookup
	// (relpath1238 shape).
	t.Setenv("PATH", ".:"+late)
	got, err = resolveCommand1259("fakebin1259")
	if err != nil || got != real {
		t.Errorf("relative-entry PATH = %q, %v; want %q", got, err, real)
	}

	// Slash name: explicit path passes through LookPath.
	got, err = resolveCommand1259(real)
	if err != nil || got != real {
		t.Errorf("slash path = %q, %v; want %q", got, err, real)
	}
}
