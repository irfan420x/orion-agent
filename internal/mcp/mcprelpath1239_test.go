package mcp

// mcprelpath1239: a relative PATH entry ("." or "bin") in the
// server env must never resolve a bare MCP server command
// against the daemon cwd — Go's exec.LookPath refuses that
// shape (ErrDot) and relpath1238 closed it in the tools env
// walk; the MCP env walk (mcppath1228) is the twin. A binary
// planted in the daemon cwd (a repo checkout) must not become
// the MCP server. Public seam: Client.Start + ListTools,
// sandbox opted out like mcppath1228.

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestMCPRelPath1239RelativeEntryRefused(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	script := "#!/bin/sh\n" +
		"exec \"" + exe + "\" -test.run=TestFakeMCPServerProcess -test.count=1\n"
	plant := func(dir string) {
		t.Helper()
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "fake-mcp-1239"), []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	cwd := t.TempDir()
	t.Chdir(cwd)
	plant(cwd)                       // ./fake-mcp-1239 via "." entry
	plant(filepath.Join(cwd, "bin")) // bin/fake-mcp-1239 via "bin" entry
	off := false
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	for _, pathVal := range []string{".", "bin", ".:bin", "bin:."} {
		c := NewClient("fake1239", ServerConfig{
			Command: "fake-mcp-1239",
			Env: map[string]string{
				"ORION_TEST_FAKE_MCP_SERVER": "1",
				"PATH":                       pathVal,
			},
			Sandbox: &off,
		}, t.TempDir())
		err := c.Start(ctx)
		if err == nil {
			_ = c.Close()
			t.Errorf("PATH=%q: Start succeeded via cwd-relative entry, want not-found refusal", pathVal)
			continue
		}
		if !strings.Contains(err.Error(), "not found in PATH") {
			t.Errorf("PATH=%q: Start error %q, want not-found in PATH", pathVal, err)
		}
	}

	// Absolute entries still resolve, and win over a relative
	// entry listed first.
	abs := t.TempDir()
	plant(abs)
	c := NewClient("fake1239", ServerConfig{
		Command: "fake-mcp-1239",
		Env: map[string]string{
			"ORION_TEST_FAKE_MCP_SERVER": "1",
			"PATH":                       ".:" + abs,
		},
		Sandbox: &off,
	}, t.TempDir())
	if err := c.Start(ctx); err != nil {
		t.Fatalf("Start with relative-first + absolute PATH: %v", err)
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
