package app

// statecap27 r276: os.WriteFile follows symlinks (truncates the
// target, creates a dangling link's target) and blocks forever
// on a FIFO (O_WRONLY waits for a reader). Planted entry at the
// write path must be refused promptly via the existing error
// leg, plant untouched; regular-file overwrite unchanged.

import (
	"fmt"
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
	statecap27Prompt(t, "writeExportFile", func() { err = writeExportFile(fifo, []byte("x")) })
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
	if err := writeExportFile(link, []byte("pwned")); err == nil {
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
	if err := writeExportFile(dangling, []byte("x")); err == nil {
		t.Fatal("write through dangling symlink returned nil error")
	}
	if _, err := os.Lstat(created); !os.IsNotExist(err) {
		t.Fatalf("dangling symlink target created (lstat err=%v)", err)
	}
}

func TestStatecap27WriteRegularOverwritePreserved(t *testing.T) {
	path := filepath.Join(t.TempDir(), "out")
	if err := writeExportFile(path, []byte("first")); err != nil {
		t.Fatal(err)
	}
	if err := writeExportFile(path, []byte("second-longer")); err != nil {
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

func TestStatecap27ExportSymlinkPlantRefused(t *testing.T) {
	a := testApp(t)
	defer a.Close()
	exports := filepath.Join(a.Config.DataDir, "exports")
	if err := os.MkdirAll(exports, 0o700); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(t.TempDir(), "target")
	if err := os.WriteFile(target, []byte("orig"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, off := range []time.Duration{0, time.Second, 2 * time.Second} {
		stamp := time.Now().Add(off).Format("20060102-150405")
		link := filepath.Join(exports, fmt.Sprintf("conversation-%d-%s.md", 111, stamp))
		_ = os.Symlink(target, link)
	}
	if _, _, err := a.ExportConversation(111, "chat A", 0, 0); err == nil {
		t.Fatal("ExportConversation onto symlink plant returned nil error")
	}
	data, err := os.ReadFile(target)
	if err != nil || string(data) != "orig" {
		t.Fatalf("export symlink target = %q, %v; want orig untouched", data, err)
	}
}
