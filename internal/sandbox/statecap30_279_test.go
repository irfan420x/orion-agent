package sandbox

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

// statecap30 r279: installSeccompLauncher plain os.Open +
// unbounded copy (FIFO hang / device disk-fill); /etc copy
// Lstat-then-WriteFile followed a planted dst symlink.
// Both refuse promptly, victim intact, regular copy preserved.

func TestInstallSeccompLauncherFIFORefused30(t *testing.T) {
	dir := t.TempDir()
	fifo := filepath.Join(dir, "launcher")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- installSeccompLauncher(fifo, dir) }()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("installSeccompLauncher(FIFO) = nil, want refusal")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("installSeccompLauncher(FIFO) blocked")
	}
	real := filepath.Join(dir, "real-launcher")
	if err := os.WriteFile(real, []byte("ELF-fake"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := installSeccompLauncher(real, dir); err != nil {
		t.Fatalf("installSeccompLauncher(regular): %v", err)
	}
	data, err := os.ReadFile(filepath.Join(dir, launcherName))
	if err != nil || string(data) != "ELF-fake" {
		t.Fatalf("installed = %q, %v", data, err)
	}
}

func TestCopyEtcFileSymlinkDstIntact30(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "passwd")
	if err := os.WriteFile(src, []byte("root:x:0:0\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	victim := filepath.Join(dir, "victim")
	if err := os.WriteFile(victim, []byte("victim-data"), 0o644); err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(dir, "dst-passwd")
	if err := os.Symlink(victim, dst); err != nil {
		t.Fatal(err)
	}
	// Planted dst (symlink) = already-present leg: skip, no follow.
	if err := copyEtcFile(dst, src); err != nil {
		t.Fatalf("copyEtcFile(symlink dst): %v", err)
	}
	data, _ := os.ReadFile(victim)
	if string(data) != "victim-data" {
		t.Fatalf("victim = %q, want intact (WriteFile followed symlink)", data)
	}
	// FIFO src refused promptly, no dst created.
	fifo := filepath.Join(dir, "fifo-src")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Fatal(err)
	}
	dst2 := filepath.Join(dir, "dst2")
	done := make(chan error, 1)
	go func() { done <- copyEtcFile(dst2, fifo) }()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("copyEtcFile(FIFO src) = nil, want refusal")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("copyEtcFile(FIFO src) blocked")
	}
	// Happy path.
	dst3 := filepath.Join(dir, "dst3")
	if err := copyEtcFile(dst3, src); err != nil {
		t.Fatalf("copyEtcFile(regular): %v", err)
	}
	data, err := os.ReadFile(dst3)
	if err != nil || string(data) != "root:x:0:0\n" {
		t.Fatalf("dst3 = %q, %v", data, err)
	}
}
