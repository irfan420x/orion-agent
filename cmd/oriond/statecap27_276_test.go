package main

// statecap27 r276: os.WriteFile follows symlinks (truncates the
// target, creates a dangling link's target) and blocks forever
// on a FIFO (O_WRONLY waits for a reader). Planted entry at the
// write path must be refused promptly via the existing error
// leg, plant untouched; regular-file overwrite unchanged.

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

func statecap27Prompt(t *testing.T, what string, fn func()) {
	t.Helper()
	done := make(chan struct{})
	go func() { defer close(done); fn() }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatalf("%s blocked on FIFO write path", what)
	}
}

func TestStatecap27WriteFIFORefusedPromptly(t *testing.T) {
	fifo := filepath.Join(t.TempDir(), "out")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Fatal(err)
	}
	var err error
	statecap27Prompt(t, "writeAllowAllState", func() { err = writeAllowAllState(fifo, []byte("x")) })
	if err == nil {
		t.Fatal("write to FIFO returned nil error, want refusal")
	}
}

func TestStatecap27WriteSymlinkRefusedTargetUntouched(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "target")
	if err := os.WriteFile(target, []byte("orig"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	if err := writeAllowAllState(link, []byte("pwned")); err == nil {
		t.Fatal("write through symlink returned nil error, want refusal")
	}
	data, err := os.ReadFile(target)
	if err != nil || string(data) != "orig" {
		t.Fatalf("symlink target = %q, %v; want orig untouched", data, err)
	}
	dangling := filepath.Join(dir, "dangle")
	created := filepath.Join(dir, "created")
	if err := os.Symlink(created, dangling); err != nil {
		t.Fatal(err)
	}
	if err := writeAllowAllState(dangling, []byte("x")); err == nil {
		t.Fatal("write through dangling symlink returned nil error")
	}
	if _, err := os.Lstat(created); !os.IsNotExist(err) {
		t.Fatalf("dangling symlink target created (lstat err=%v)", err)
	}
}

func TestStatecap27WriteRegularOverwritePreserved(t *testing.T) {
	path := filepath.Join(t.TempDir(), "out")
	if err := writeAllowAllState(path, []byte("first")); err != nil {
		t.Fatal(err)
	}
	if err := writeAllowAllState(path, []byte("second-longer")); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil || string(data) != "second-longer" {
		t.Fatalf("regular overwrite = %q, %v", data, err)
	}
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("mode = %v, %v; want 0600", info.Mode(), err)
	}
}

func TestStatecap27NeutralizeRegularFuturePreserved(t *testing.T) {
	dataDir := t.TempDir()
	future := time.Now().Add(time.Hour).Format(time.RFC3339Nano)
	path := filepath.Join(dataDir, "allow-all-until")
	if err := os.WriteFile(path, []byte(future+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	closed, err := neutralizeRestoredAllowAll(dataDir)
	if err != nil || !closed {
		t.Fatalf("neutralize = %v, %v; want true, nil", closed, err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	deadline, err := time.Parse(time.RFC3339Nano, string(data[:len(data)-1]))
	if err != nil || deadline.After(time.Now()) {
		t.Fatalf("deadline after neutralize = %q, %v; want past", data, err)
	}
}
