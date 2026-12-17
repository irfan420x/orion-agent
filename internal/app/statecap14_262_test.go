package app

// statecap14 r262: per-chat provider.json override read must be
// bounded (cap 64KiB, regular-file only, FIFO must not block);
// missing -> no override, corrupt/over-cap -> error.

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestStatecap14ProviderOverrideOverCapRefused(t *testing.T) {
	dir := t.TempDir()
	big := `{"provider":"deepseek","model":"x"}` + strings.Repeat(" ", 64<<10)
	if err := os.WriteFile(filepath.Join(dir, chatProviderOverrideFile), []byte(big), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := readChatProviderOverride(dir); err == nil {
		t.Fatal("over-cap provider override loaded without error")
	}
}

func TestStatecap14ProviderOverrideFIFODoesNotBlock(t *testing.T) {
	dir := t.TempDir()
	if err := syscall.Mkfifo(filepath.Join(dir, chatProviderOverrideFile), 0o600); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { _, _, _, err := readChatProviderOverride(dir); done <- err }()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("FIFO provider override loaded without error")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("readChatProviderOverride blocked on FIFO")
	}
}

func TestStatecap14ProviderOverrideMissingValidSymlinkUnchanged(t *testing.T) {
	dir := t.TempDir()
	if p, m, off, err := readChatProviderOverride(dir); err != nil || p != "" || m != "" || off {
		t.Fatalf("missing: %q %q %v %v", p, m, off, err)
	}
	real := filepath.Join(dir, "real.json")
	if err := os.WriteFile(real, []byte(`{"provider":"DeepSeek","model":"x","free_pool_off":true}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, filepath.Join(dir, chatProviderOverrideFile)); err != nil {
		t.Fatal(err)
	}
	p, m, off, err := readChatProviderOverride(dir)
	if err != nil || p != "deepseek" || m != "x" || !off {
		t.Fatalf("valid via symlink: %q %q %v %v", p, m, off, err)
	}
}
