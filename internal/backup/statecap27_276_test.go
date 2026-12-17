package backup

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
	statecap27Prompt(t, "writeManifestFile", func() { err = writeManifestFile(fifo, []byte("x")) })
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
	if err := writeManifestFile(link, []byte("pwned")); err == nil {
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
	if err := writeManifestFile(dangling, []byte("x")); err == nil {
		t.Fatal("write through dangling symlink returned nil error")
	}
	if _, err := os.Lstat(created); !os.IsNotExist(err) {
		t.Fatalf("dangling symlink target created (lstat err=%v)", err)
	}
}

func TestStatecap27WriteRegularOverwritePreserved(t *testing.T) {
	path := filepath.Join(t.TempDir(), "out")
	if err := writeManifestFile(path, []byte("first")); err != nil {
		t.Fatal(err)
	}
	if err := writeManifestFile(path, []byte("second-longer")); err != nil {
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

func TestStatecap27SnapshotOverCopiedManifestPreserved(t *testing.T) {
	dataDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dataDir, manifestFileName), []byte("user file"), 0o600); err != nil {
		t.Fatal(err)
	}
	dst, err := Snapshot(dataDir, filepath.Join(t.TempDir(), "backups"))
	if err != nil {
		t.Fatalf("Snapshot with data-root manifest.json: %v", err)
	}
	man, err := readManifest(filepath.Join(dst, manifestFileName))
	if err != nil || len(man) == 0 {
		t.Fatalf("snapshot manifest unreadable: %v", err)
	}
}
