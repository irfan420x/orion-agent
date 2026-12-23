package mcp

// mcppath1228: a bare MCP server command installed in
// ~/.local/bin (the uvx shape) must resolve and run even when
// the daemon PATH lacks ~/.local/bin — the path1216 daemon
// shape shell_exec/code_exec already handle. The child env
// must carry ~/.local/bin on PATH too (server children).
// Public seam: Client.Start + ListTools, sandbox opted out
// (a sandboxed server still refuses a ~/.local/bin binary
// with its own clear error; this leg is the unsandboxed one).

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestMCPPath1228BareCommandInLocalBin(t *testing.T) {
	home := t.TempDir()
	localBin := filepath.Join(home, ".local", "bin")
	if err := os.MkdirAll(localBin, 0o755); err != nil {
		t.Fatal(err)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	// The fake server script also pins the child-env leg: it
	// refuses to start unless its own PATH contains
	// $HOME/.local/bin.
	script := "#!/bin/sh\n" +
		"case \":$PATH:\" in *\":$HOME/.local/bin:\"*) ;; *) exit 3;; esac\n" +
		"exec \"" + exe + "\" -test.run=TestFakeMCPServerProcess -test.count=1\n"
	if err := os.WriteFile(filepath.Join(localBin, "fake-mcp-1228"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("PATH", "/usr/bin:/bin") // daemon shape: no ~/.local/bin
	off := false
	c := NewClient("fake1228", ServerConfig{
		Command: "fake-mcp-1228",
		Env:     map[string]string{"ORION_TEST_FAKE_MCP_SERVER": "1"},
		Sandbox: &off,
	}, t.TempDir())
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := c.Start(ctx); err != nil {
		t.Fatalf("Start bare ~/.local/bin server: %v", err)
	}
	defer func() { _ = c.Close() }()
	tools, err := c.ListTools(ctx)
	if err != nil {
		t.Fatalf("ListTools: %v", err)
	}
	if len(tools) == 0 {
		t.Fatal("ListTools returned no tools")
	}
}
