package tools

// F34: shell exit code must reach core as a typed number on
// ToolResult, not only as the "exit_code: N" text prefix core
// would have to sniff. Seam: shellExecTool.ExecuteResult and the
// registry dispatch that carries its result to core.

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func f34ExitCode(t *testing.T, res ToolResult) int {
	t.Helper()
	if res.ExitCode == nil {
		t.Fatalf("ExitCode=nil, want typed code (text %q)", res.Text)
	}
	return *res.ExitCode
}

func TestF34ShellExitCodeTyped(t *testing.T) {
	tool := &shellExecTool{}
	dir := t.TempDir()
	file := filepath.Join(dir, "hay.txt")
	if err := os.WriteFile(file, []byte("needle-free\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Search with no match: exit 1, typed, still Failed at the
	// tool layer (core decides whether it is a benign probe).
	res, err := tool.ExecuteResult(context.Background(),
		mustJSON(t, map[string]any{"command": "grep -q absent-pattern " + file}))
	if err != nil {
		t.Fatalf("grep no-match: %v", err)
	}
	if got := f34ExitCode(t, res); got != 1 || !res.Failed {
		t.Fatalf("grep no-match ExitCode=%d Failed=%v, want 1/true (text %q)", got, res.Failed, res.Text)
	}

	// Command missing: exit 127, never conflated with 1.
	res, err = tool.ExecuteResult(context.Background(),
		mustJSON(t, map[string]any{"command": "orion-f34-no-such-command-xyz"}))
	if err != nil {
		t.Fatalf("missing command: %v", err)
	}
	if got := f34ExitCode(t, res); got != 127 || !res.Failed {
		t.Fatalf("missing command ExitCode=%d Failed=%v, want 127/true (text %q)", got, res.Failed, res.Text)
	}

	// A number inside the output does not change the status:
	// printing "exit_code: 127" and exiting 0 is a success with
	// typed code 0 (pointer distinguishes 0 from "no code").
	res, err = tool.ExecuteResult(context.Background(),
		mustJSON(t, map[string]any{"command": "printf 'exit_code: 127\\n1\\n'"}))
	if err != nil {
		t.Fatalf("echo number: %v", err)
	}
	if got := f34ExitCode(t, res); got != 0 || res.Failed {
		t.Fatalf("echo number ExitCode=%d Failed=%v, want 0/false (text %q)", got, res.Failed, res.Text)
	}
	if !strings.Contains(res.Text, "exit_code: 127") {
		t.Fatalf("payload lost printed number: %q", res.Text)
	}

	// And printing 1 while exiting 7 stays exit 7.
	res, err = tool.ExecuteResult(context.Background(),
		mustJSON(t, map[string]any{"command": "echo 1; exit 7"}))
	if err != nil {
		t.Fatalf("exit 7: %v", err)
	}
	if got := f34ExitCode(t, res); got != 7 || !res.Failed {
		t.Fatalf("exit 7 ExitCode=%d Failed=%v, want 7/true (text %q)", got, res.Failed, res.Text)
	}
}

// The typed code survives registry dispatch (the path core uses),
// including its redaction/truncation choke point.
func TestF34ShellExitCodeSurvivesRegistry(t *testing.T) {
	reg := NewRegistry()
	if err := reg.Register(&shellExecTool{}); err != nil {
		t.Fatal(err)
	}
	res, err := reg.ExecuteResult(context.Background(), "shell_exec",
		mustJSON(t, map[string]any{"command": "exit 127"}))
	if err != nil {
		t.Fatalf("registry ExecuteResult: %v", err)
	}
	if got := f34ExitCode(t, res); got != 127 || !res.Failed {
		t.Fatalf("registry ExitCode=%d Failed=%v, want 127/true (text %q)", got, res.Failed, res.Text)
	}
}
