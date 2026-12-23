package tools

// codeexec1218 (round 1218, path1216 named residual): code_exec
// had shell_exec's pre-1216 shape on both legs — a nonzero
// snippet exit returned (text, nil), so the agent loop counted
// it as success (repeat1182 identical-success guard / conclude
// stub on a failure), and its child env was scrubEnvMode
// verbatim, so a daemon PATH without ~/.local/bin left
// user-installed interpreters/tools unfound in full mode.
// Seams: codeExecTool.Execute / ExecuteResult (public tool
// interface), full mode (sandbox Prepare overwrites PATH with
// its fixed in-sandbox value in default mode, as with shell).

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/irfan/orion/internal/accessmode"
)

func TestCodeExec1218NonzeroExitIsFailedResult(t *testing.T) {
	tool := &codeExecTool{mode: accessmode.Full}
	res, err := tool.ExecuteResult(context.Background(), mustJSON(t, map[string]any{
		"language": "python", "code": "import sys\nprint('nope')\nsys.exit(7)",
	}))
	if err != nil {
		t.Fatalf("ExecuteResult: %v", err)
	}
	if !res.Failed {
		t.Fatalf("exit 7 result Failed=false, want true (text %q)", res.Text)
	}
	if !strings.Contains(res.Text, "exit_code: 7") || !strings.Contains(res.Text, "nope") {
		t.Fatalf("payload changed: %q", res.Text)
	}
	res, err = tool.ExecuteResult(context.Background(), mustJSON(t, map[string]any{
		"language": "python", "code": "print('ok')",
	}))
	if err != nil {
		t.Fatalf("ExecuteResult ok: %v", err)
	}
	if res.Failed || !strings.Contains(res.Text, "exit_code: 0") || !strings.Contains(res.Text, "ok") {
		t.Fatalf("exit 0 result Failed=%v text=%q, want success", res.Failed, res.Text)
	}
	// Execute stays the text-only view of the same result.
	out, err := tool.Execute(context.Background(), mustJSON(t, map[string]any{
		"language": "python", "code": "import sys\nsys.exit(7)",
	}))
	if err != nil || !strings.Contains(out, "exit_code: 7") {
		t.Fatalf("Execute text view: out=%q err=%v", out, err)
	}
}

// The PATH leg: daemon-shaped PATH without ~/.local/bin, the
// interpreter only in ~/.local/bin. Bare `python3` (the fixed
// bootstrap name) must resolve there, and its nonzero exit must
// still be a typed failure.
func TestCodeExec1218FindsLocalBinInterpreter(t *testing.T) {
	home := t.TempDir()
	bin := filepath.Join(home, ".local", "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	script := "#!/bin/sh\necho fake-python3-1218\nexit 3\n"
	if err := os.WriteFile(filepath.Join(bin, "python3"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("PATH", "/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin")
	tool := &codeExecTool{mode: accessmode.Full}
	res, err := tool.ExecuteResult(context.Background(), mustJSON(t, map[string]any{
		"language": "python", "code": "print('never runs')",
	}))
	if err != nil {
		t.Fatalf("ExecuteResult: %v", err)
	}
	if !strings.Contains(res.Text, "fake-python3-1218") || !strings.Contains(res.Text, "exit_code: 3") {
		t.Fatalf("bare python3 not found via ~/.local/bin: %q", res.Text)
	}
	if !res.Failed {
		t.Fatalf("exit 3 result Failed=false, want true (text %q)", res.Text)
	}
}
