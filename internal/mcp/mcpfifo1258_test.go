package mcp

// mcpfifo1258: resolveServerCommandInEnv1228's PATH walk
// accepted any non-directory with an exec bit, so an executable
// FIFO in an early PATH dir shadowed the real MCP server binary
// later in PATH (fifoexec1257/secexec1256 shape) — Start then
// exec'd the FIFO and failed although a usable server existed.
// Only an executable regular file may resolve; a symlink to one
// still does (Stat follows it). Public seam: Client.Start +
// ListTools, sandbox opted out like mcppath1228.

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestMCPFifo1258ExecutableRegularOnly(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	script := "#!/bin/sh\n" +
		"exec \"" + exe + "\" -test.run=TestFakeMCPServerProcess -test.count=1\n"

	early := t.TempDir()
	fifo := filepath.Join(early, "fake-mcp-1258")
	if err := syscall.Mkfifo(fifo, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(fifo, 0o755); err != nil {
		t.Fatal(err)
	}
	late := t.TempDir()
	if err := os.WriteFile(filepath.Join(late, "fake-mcp-1258"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	off := false
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	start := func(pathVal string) (*Client, error) {
		c := NewClient("fake1258", ServerConfig{
			Command: "fake-mcp-1258",
			Env: map[string]string{
				"ORION_TEST_FAKE_MCP_SERVER": "1",
				"PATH":                       pathVal,
			},
			Sandbox: &off,
		}, t.TempDir())
		return c, c.Start(ctx)
	}

	// FIFO first in PATH must not shadow the real server.
	c, err := start(early + ":" + late)
	if err != nil {
		t.Fatalf("Start with FIFO-shadowed PATH: %v (FIFO must not shadow the real server)", err)
	}
	tools, err := c.ListTools(ctx)
	if err != nil {
		t.Fatalf("ListTools: %v", err)
	}
	if len(tools) == 0 {
		t.Fatal("ListTools returned no tools")
	}
	_ = c.Close()

	// FIFO-only PATH is not-found, not an exec attempt.
	c, err = start(early)
	if err == nil {
		_ = c.Close()
		t.Fatal("Start with FIFO-only PATH succeeded, want not-found refusal")
	}
	if !strings.Contains(err.Error(), "not found in PATH") {
		t.Errorf("FIFO-only Start error %q, want not-found in PATH", err)
	}

	// Symlink to an executable regular file still resolves.
	linkDir := t.TempDir()
	if err := os.Symlink(filepath.Join(late, "fake-mcp-1258"), filepath.Join(linkDir, "fake-mcp-1258")); err != nil {
		t.Fatal(err)
	}
	c, err = start(linkDir)
	if err != nil {
		t.Fatalf("Start with symlink PATH: %v", err)
	}
	_ = c.Close()
}
