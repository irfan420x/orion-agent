package config

// statecap14 r262: config.json load (Load + LoadDataDir) must be
// bounded (cap 4MiB, regular-file only, FIFO must not block);
// missing -> defaults, corrupt/over-cap -> error, file untouched.

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestStatecap14ConfigOverCapRefused(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	big := `{"data_dir":"` + dir + `"}` + strings.Repeat(" ", 4<<20)
	if err := os.WriteFile(path, []byte(big), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(path); err == nil {
		t.Fatal("over-cap config loaded without error")
	}
	if _, err := LoadDataDir(path); err == nil {
		t.Fatal("over-cap config LoadDataDir without error")
	}
	after, err := os.ReadFile(path)
	if err != nil || string(after) != big {
		t.Fatalf("file changed: err=%v identical=%v", err, string(after) == big)
	}
}

func TestStatecap14ConfigFIFODoesNotBlock(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	if err := syscall.Mkfifo(path, 0o600); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 2)
	go func() { _, err := Load(path); done <- err }()
	go func() { _, err := LoadDataDir(path); done <- err }()
	for i := 0; i < 2; i++ {
		select {
		case err := <-done:
			if err == nil {
				t.Fatal("FIFO config loaded without error")
			}
		case <-time.After(5 * time.Second):
			t.Fatal("config load blocked on FIFO")
		}
	}
}

func TestStatecap14ConfigMissingValidSymlinkUnchanged(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	if _, err := Load(path); err != nil {
		t.Fatalf("missing Load: %v", err)
	}
	if _, err := LoadDataDir(path); err != nil {
		t.Fatalf("missing LoadDataDir: %v", err)
	}
	real := filepath.Join(dir, "real.json")
	if err := os.WriteFile(real, []byte(`{"data_dir":"`+dir+`"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, path); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("symlink-to-regular Load: %v", err)
	}
	if cfg.DataDir != dir {
		t.Fatalf("DataDir = %q, want %q", cfg.DataDir, dir)
	}
	got, err := LoadDataDir(path)
	if err != nil || got != dir {
		t.Fatalf("LoadDataDir = %q, %v; want %q", got, err, dir)
	}
}
