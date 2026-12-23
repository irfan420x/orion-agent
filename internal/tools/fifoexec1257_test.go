package tools

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

// fifoexec1257: lookPathInEnv1227 accepted any non-directory with
// an exec bit, so an executable FIFO in an early PATH dir
// shadowed the real binary later in PATH (secexec1256 shape) —
// exec then failed although a usable binary existed. Only an
// executable regular file may resolve; a symlink to one still
// does (Stat follows it).
func TestLookPathInEnvExecutableRegularOnly1257(t *testing.T) {
	early := t.TempDir()
	late := t.TempDir()
	fifo := filepath.Join(early, "fakebin1257")
	if err := syscall.Mkfifo(fifo, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(fifo, 0o755); err != nil {
		t.Fatal(err)
	}
	real := filepath.Join(late, "fakebin1257")
	if err := os.WriteFile(real, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	got, err := lookPathInEnv1227("fakebin1257", []string{"PATH=" + early + ":" + late})
	if err != nil || got != real {
		t.Errorf("FIFO-shadowed PATH = %q, %v; want %q (FIFO must not shadow the real binary)", got, err, real)
	}
	if got, err := lookPathInEnv1227("fakebin1257", []string{"PATH=" + early}); err == nil {
		t.Errorf("FIFO-only PATH resolved %q, want not-found", got)
	}

	// Symlink to an executable regular file still resolves.
	linkDir := t.TempDir()
	link := filepath.Join(linkDir, "fakebin1257")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	got, err = lookPathInEnv1227("fakebin1257", []string{"PATH=" + linkDir})
	if err != nil || got != link {
		t.Errorf("symlink PATH = %q, %v; want %q", got, err, link)
	}
}
