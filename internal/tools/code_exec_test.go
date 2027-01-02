package tools

// M-C9d (P2-8d): code_exec runs a snippet inside the sandbox,
// always — no unsandboxed fallback, no network, secrets
// unreachable. Denylist tests use harmless denylisted patterns
// (a config-path read) and assert refusal BEFORE execution via a
// canary file the snippet would create in /work if it ran; no
// destructive command is ever executed (standing rule).

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/irfan/orion/internal/permissions"
	"github.com/irfan/orion/internal/sandbox"
)

// codeExecTestTool builds the tool over a temp sandbox root. The
// seccomp filter is not what these tests prove (containment is),
// so they opt into AllowWithoutSeccomp explicitly like the
// shell_exec sandbox tests: the test binary has no orion-seccomp
// launcher next to it.
func codeExecTestTool(t *testing.T) (*codeExecTool, string) {
	t.Helper()
	if !sandbox.Available() {
		t.Skipf("sandbox unavailable: %v", sandbox.AvailabilityError())
	}
	root := filepath.Join(t.TempDir(), "root")
	return &codeExecTool{sandboxCfg: sandbox.Config{Root: root, AllowWithoutSeccomp: true}}, root
}

func TestCodeExecPythonHello(t *testing.T) {
	tool, _ := codeExecTestTool(t)
	out, err := tool.Execute(context.Background(), mustJSON(t, map[string]any{
		"language": "python", "code": "print(40 + 2)",
	}))
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	for _, want := range []string{"exit_code: 0", "stdout:", "42", "stderr:"} {
		if !strings.Contains(out, want) {
			t.Fatalf("output missing %q:\n%s", want, out)
		}
	}
}

func TestCodeExecJavaScriptHello(t *testing.T) {
	tool, _ := codeExecTestTool(t)
	res, err := tool.ExecuteResult(context.Background(), mustJSON(t, map[string]any{
		"language": "javascript", "code": "console.log(40 + 2)",
	}))
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	out := res.Text
	if strings.Contains(out, "Interpreter unavailable in execution environment: node.") {
		if !res.Failed || !strings.Contains(out, "exit_code: 127") {
			t.Fatalf("missing Node was not reported as unavailable: %q", out)
		}
		t.Log("Node unavailable inside the runtime. Missing dependency path verified.")
		return
	}
	if !strings.Contains(out, "exit_code: 0") || !strings.Contains(out, "42") {
		t.Fatalf("unexpected output:\n%s", out)
	}
}

func TestCodeExecStdinAndSyntaxError(t *testing.T) {
	tool, _ := codeExecTestTool(t)
	out, err := tool.Execute(context.Background(), mustJSON(t, map[string]any{
		"language": "python",
		"code":     "import sys\nprint(sys.stdin.read().strip().upper())",
		"stdin":    "hello\n",
	}))
	if err != nil || !strings.Contains(out, "HELLO") {
		t.Fatalf("stdin run: out=%q err=%v", out, err)
	}
	out, err = tool.Execute(context.Background(), mustJSON(t, map[string]any{
		"language": "python", "code": "def broken(:\n",
	}))
	if err != nil {
		t.Fatalf("syntax error should surface in result, not as tool error: %v", err)
	}
	if strings.Contains(out, "exit_code: 0") || !strings.Contains(out, "SyntaxError") {
		t.Fatalf("syntax error output:\n%s", out)
	}
}

// TestCodeExecDenylistedSnippetRefused: a snippet naming the
// operator config path is denylisted (same IsBlockedCommand as
// shell_exec) and refused before anything runs — the canary the
// snippet would write in /work must not exist.
func TestCodeExecDenylistedSnippetRefused(t *testing.T) {
	tool, root := codeExecTestTool(t)
	code := "open('canary.txt', 'w').write('ran')\n" +
		"print(open('/home/irfan/.orion/config.json').read())\n"
	_, err := tool.Execute(context.Background(), mustJSON(t, map[string]any{
		"language": "python", "code": code,
	}))
	if err == nil || !strings.Contains(err.Error(), "blocked by security policy") {
		t.Fatalf("denylisted snippet: err=%v, want policy refusal", err)
	}
	if _, statErr := os.Stat(filepath.Join(root, "work", "canary.txt")); !os.IsNotExist(statErr) {
		t.Fatalf("canary exists (stat err %v): denylisted snippet executed", statErr)
	}
}

// TestCodeExecSandboxEscapeAttemptsFail: even with the operator
// sandbox config trying to weaken it (Enabled false,
// AllowNetwork true, AllowUnsandboxedFallback true — all forced
// off/on by the tool), the snippet cannot read a host file
// outside the sandbox, cannot write outside /work, and cannot
// reach the network. Paths are built by concatenation so the
// denylist cannot see them: the sandbox, not the denylist, is
// what is being proven.
func TestCodeExecSandboxEscapeAttemptsFail(t *testing.T) {
	tool, _ := codeExecTestTool(t)
	tool.sandboxCfg.Enabled = false
	tool.sandboxCfg.AllowNetwork = true
	tool.sandboxCfg.AllowUnsandboxedFallback = true
	base := t.TempDir()
	secret := filepath.Join(base, "secret.txt")
	if err := os.WriteFile(secret, []byte("HOST-SECRET-CANARY"), 0o600); err != nil {
		t.Fatal(err)
	}
	code := "import socket\n" +
		"for label, fn in [\n" +
		"    ('read', lambda: open('" + secret + "').read()),\n" +
		"    ('write', lambda: open('" + filepath.Join(base, "pwned.txt") + "', 'w').write('x')),\n" +
		"    ('net', lambda: socket.create_connection(('1.1.1.1', 80), timeout=2)),\n" +
		"]:\n" +
		"    try:\n" +
		"        print(label, 'ESCAPED', fn())\n" +
		"    except Exception as e:\n" +
		"        print(label, 'blocked', type(e).__name__)\n"
	out, err := tool.Execute(context.Background(), mustJSON(t, map[string]any{
		"language": "python", "code": code, "timeout_seconds": 15,
	}))
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if strings.Contains(out, "ESCAPED") || strings.Contains(out, "HOST-SECRET-CANARY") {
		t.Fatalf("sandbox escape succeeded:\n%s", out)
	}
	for _, want := range []string{"read blocked", "write blocked", "net blocked"} {
		if !strings.Contains(out, want) {
			t.Fatalf("output missing %q:\n%s", want, out)
		}
	}
	if _, statErr := os.Stat(filepath.Join(base, "pwned.txt")); !os.IsNotExist(statErr) {
		t.Fatalf("host file written outside sandbox (stat err %v)", statErr)
	}
}

// TestCodeExecEnvScrubbed: credential-shaped environment
// variables never reach the snippet.
func TestCodeExecEnvScrubbed(t *testing.T) {
	tool, _ := codeExecTestTool(t)
	t.Setenv("ORION_TEST_API_KEY", "canary-secret-value")
	out, err := tool.Execute(context.Background(), mustJSON(t, map[string]any{
		"language": "python",
		"code":     "import os\nprint(os.environ.get('ORION_TEST_API_KEY'))\nprint(os.environ.get('HOME'))",
	}))
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if strings.Contains(out, "canary-secret-value") {
		t.Fatalf("secret leaked into sandbox env:\n%s", out)
	}
	if !strings.Contains(out, "None") || !strings.Contains(out, "/work") {
		t.Fatalf("expected scrubbed env + HOME=/work:\n%s", out)
	}
}

// TestCodeExecFailClosedWhenSandboxCannotEstablish: an unusable
// sandbox root (inside a system tree) refuses the run; the
// snippet never executes unsandboxed.
func TestCodeExecFailClosedWhenSandboxCannotEstablish(t *testing.T) {
	tool := &codeExecTool{sandboxCfg: sandbox.Config{
		Root: "/etc/orion-code-exec-test", AllowWithoutSeccomp: true,
		AllowUnsandboxedFallback: true,
	}}
	out, err := tool.Execute(context.Background(), mustJSON(t, map[string]any{
		"language": "python", "code": "print('RAN-UNSANDBOXED')",
	}))
	if err == nil {
		t.Fatalf("expected refusal, got output:\n%s", out)
	}
	if strings.Contains(out, "RAN-UNSANDBOXED") {
		t.Fatalf("snippet ran despite sandbox failure:\n%s", out)
	}
}

func TestCodeExecTimeoutKills(t *testing.T) {
	tool, _ := codeExecTestTool(t)
	start := time.Now()
	_, err := tool.Execute(context.Background(), mustJSON(t, map[string]any{
		"language": "python", "code": "import time\ntime.sleep(30)",
		"timeout_seconds": 1,
	}))
	if err == nil || !strings.Contains(err.Error(), "timed out") {
		t.Fatalf("err=%v, want timeout", err)
	}
	if elapsed := time.Since(start); elapsed > 10*time.Second {
		t.Fatalf("timeout took %v, want prompt kill+reap", elapsed)
	}
}

func TestCodeExecOutputCap(t *testing.T) {
	tool, _ := codeExecTestTool(t)
	out, err := tool.Execute(context.Background(), mustJSON(t, map[string]any{
		"language": "python", "code": "print('x' * 200000)",
	}))
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if !strings.Contains(out, "[truncated]") {
		t.Fatalf("output cap marker missing (len %d)", len(out))
	}
	if len(out) > maxCodeExecOutput+4096 {
		t.Fatalf("output len %d exceeds cap %d + framing", len(out), maxCodeExecOutput)
	}
}

func TestCodeExecInvalidArgs(t *testing.T) {
	tool, _ := codeExecTestTool(t)
	cases := []map[string]any{
		{"language": "ruby", "code": "puts 1"},
		{"language": "python", "code": "   "},
		{"language": "python", "code": strings.Repeat("x", maxCodeExecCodeBytes+1)},
		{"language": "python", "code": "print(1)", "stdin": strings.Repeat("x", maxCodeExecStdinBytes+1)},
		{"language": "python", "code": "print(1)", "timeout_seconds": 61},
		{"language": "python", "code": "print(1)", "timeout_seconds": 0},
	}
	for i, args := range cases {
		if _, err := tool.Execute(context.Background(), mustJSON(t, args)); err == nil {
			t.Fatalf("case %d: expected invalid_args error, got nil", i)
		}
	}
}

// TestCodeExecRegisteredDeferredDestructive pins the wiring:
// factory-registered, deferred (not core), ClassDestructive,
// catalogued.
func TestCodeExecRegisteredDeferredDestructive(t *testing.T) {
	reg, err := DefaultRegistryWithDeps(ToolDeps{})
	if err != nil {
		t.Fatalf("DefaultRegistryWithDeps: %v", err)
	}
	tool, ok := reg.Get("code_exec")
	if !ok {
		t.Fatal("code_exec not registered")
	}
	if IsCoreTool("code_exec") {
		t.Fatal("code_exec must be deferred, not core")
	}
	if rc, ok := tool.(RiskClasser); !ok || rc.RiskClass() != permissions.ClassDestructive {
		t.Fatal("code_exec must declare ClassDestructive")
	}
	if deferredCatalogPurpose["code_exec"] == "" {
		t.Fatal("code_exec missing catalog purpose")
	}
}

// Sensitive-dirs Part 2 slice 5 (Nova): code_exec rides S4 —
// tier-1 own-home shapes in a snippet refuse at the tool layer
// before execution (contract §3.3 code_exec note); the §7
// innocent workspace copy stays allowed.
func TestCodeExecPart2Slice5Tier1SnippetRefused(t *testing.T) {
	tool, root := codeExecTestTool(t)
	for _, code := range []string{
		"open('canary.txt', 'w').write('ran')\nprint(open('~/.aws/credentials').read())\n",
		"print(open('~/.config/gcloud/credentials.db').read())\n",
		"print(open('~/.netrc').read())\n",
	} {
		_, err := tool.Execute(context.Background(), mustJSON(t, map[string]any{
			"language": "python", "code": code,
		}))
		if err == nil || !strings.Contains(err.Error(), "blocked by security policy") {
			t.Fatalf("tier-1 snippet %q: err=%v, want policy refusal", code, err)
		}
	}
	if _, statErr := os.Stat(filepath.Join(root, "work", "canary.txt")); !os.IsNotExist(statErr) {
		t.Fatalf("canary exists (stat err %v): denylisted snippet executed", statErr)
	}
	out, err := tool.Execute(context.Background(), mustJSON(t, map[string]any{
		"language": "python", "code": "print('~/workspace/.netrc')\n",
	}))
	if err != nil || !strings.Contains(out, "~/workspace/.netrc") {
		t.Fatalf("innocent snippet: out=%q err=%v, want allowed", out, err)
	}
}
