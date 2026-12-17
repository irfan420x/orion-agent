package mcp

// statecap14 r262: mcp.json load must enforce its existing 1MiB
// cap during the read (regular-file only, FIFO must not block);
// missing/empty -> empty config, malformed/over-cap -> error.

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestStatecap14MCPOverCapRefused(t *testing.T) {
	dir := t.TempDir()
	big := `{"mcpServers":{}}` + strings.Repeat(" ", 1<<20)
	if err := os.WriteFile(filepath.Join(dir, "mcp.json"), []byte(big), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadConfig(dir); err == nil {
		t.Fatal("over-cap mcp config loaded without error")
	}
}

func TestStatecap14MCPFIFODoesNotBlock(t *testing.T) {
	dir := t.TempDir()
	if err := syscall.Mkfifo(filepath.Join(dir, "mcp.json"), 0o600); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { _, err := LoadConfig(dir); done <- err }()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("FIFO mcp config loaded without error")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("LoadConfig blocked on FIFO")
	}
}

func TestStatecap14MCPMissingValidSymlinkUnchanged(t *testing.T) {
	dir := t.TempDir()
	cfg, err := LoadConfig(dir)
	if err != nil || len(cfg.MCPServers) != 0 {
		t.Fatalf("missing: cfg=%+v err=%v", cfg, err)
	}
	real := filepath.Join(dir, "real.json")
	if err := os.WriteFile(real, []byte(`{"mcpServers":{"x":{"command":"/bin/true"}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, filepath.Join(dir, "mcp.json")); err != nil {
		t.Fatal(err)
	}
	cfg, err = LoadConfig(dir)
	if err != nil {
		t.Fatalf("symlink-to-regular: %v", err)
	}
	if cfg.MCPServers["x"].Command != "/bin/true" {
		t.Fatalf("valid via symlink: %+v", cfg.MCPServers)
	}
}
