package tools

// P0-4 (Vega audit 65544e00, r214): full access = main-user
// shell. The sandbox decision must be mode-aware: full runs
// unsandboxed explicitly, default/zero/bogus keep today's
// fail-closed sandbox byte-identical. The egress identity layer
// must resolve scripts in the same FS view the shell will use.

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/irfan/orion/internal/accessmode"
	"github.com/irfan/orion/internal/sandbox"
	"github.com/irfan/orion/internal/security"
)

// unusableSandboxCfg is enabled but can never be established
// (root under /proc): default mode must refuse, full must run.
func unusableSandboxCfg() sandbox.Config {
	return sandbox.Config{Enabled: true, Root: "/proc/orion-sandbox-test"}
}

// Full + sandbox enabled-but-unestablishable: the command RUNS
// as the main user (host FS visible), it is not refused and
// carries no fallback warning — this is an explicit mode
// decision, not allow_unsandboxed_fallback.
func TestSandboxFullModeRunsMainUserShell(t *testing.T) {
	logged := captureLog(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	canary := filepath.Join(home, "canary.txt")
	if err := os.WriteFile(canary, []byte("HOST-HOME\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	tool := &shellExecTool{sandboxCfg: unusableSandboxCfg(), mode: accessmode.Full}
	out, err := tool.Execute(context.Background(), mustJSON(t, map[string]any{
		"command": fmt.Sprintf("cat %q; echo \"HOME=$HOME\"", canary),
	}))
	if err != nil {
		t.Fatalf("full-mode Execute refused: %v (want main-user shell run)", err)
	}
	if !strings.Contains(out, "HOST-HOME") || !strings.Contains(out, "HOME="+home) {
		t.Fatalf("full-mode shell did not see host home:\n%s", out)
	}
	if strings.Contains(out, "[warning:") {
		t.Fatalf("full-mode run must not carry a fallback warning:\n%s", out)
	}
	if !strings.Contains(logged.String(), "full access") {
		t.Fatalf("full-mode unsandboxed run must log the explicit decision, got:\n%s", logged.String())
	}
	if strings.Contains(logged.String(), "enable with `orion sandbox on`") {
		t.Fatalf("full-mode log must not advise enabling the sandbox:\n%s", logged.String())
	}
}

// Default, zero and bogus modes: byte-identical to today —
// enabled-but-unestablishable sandbox refuses, command never runs.
func TestSandboxDefaultModesStillRefuse(t *testing.T) {
	for _, mode := range []accessmode.Mode{accessmode.Default, "", "everything", "FULL "} {
		// "FULL " normalizes to full by design (Parse trims/cases);
		// it is covered by the full test, not here.
		if mode.Full() {
			continue
		}
		marker := filepath.Join(t.TempDir(), "marker.txt")
		tool := &shellExecTool{sandboxCfg: unusableSandboxCfg(), mode: mode}
		_, err := tool.Execute(context.Background(), mustJSON(t, map[string]any{
			"command": fmt.Sprintf("echo ran > %q", marker),
		}))
		if err == nil {
			t.Fatalf("mode %q: want fail-closed refusal, got nil error", mode)
		}
		if kind := toolErrKind(t, err); kind != "denied" {
			t.Fatalf("mode %q: kind = %q, want denied (%v)", mode, kind, err)
		}
		if _, err := os.Stat(marker); !os.IsNotExist(err) {
			t.Fatalf("mode %q: marker exists, command ran despite refusal", mode)
		}
	}
}

// Full mode does not widen the denylist: critical commands stay
// hard-blocked, and the env scrub still applies. The denylist leg
// is checked at the pure seam (egress852): a destructive fixture
// must never be handed to Execute on a real host.
func TestSandboxFullModeDenylistAndScrubUnchanged(t *testing.T) {
	tool := &shellExecTool{sandboxCfg: unusableSandboxCfg(), mode: accessmode.Full}
	if !security.IsBlockedCommandMode("rm -rf /", accessmode.Full) {
		t.Fatal("full mode: rm -rf / must stay hard-blocked")
	}
	t.Setenv("ORION_TEST_API_KEY", "sk-testsecretvalue")
	out, err := tool.Execute(context.Background(), mustJSON(t, map[string]any{
		"command": "echo \"key=${ORION_TEST_API_KEY:-scrubbed}\"",
	}))
	if err != nil {
		t.Fatalf("full-mode echo failed: %v", err)
	}
	if !strings.Contains(out, "key=scrubbed") || strings.Contains(out, "sk-testsecretvalue") {
		t.Fatalf("full mode must keep env scrub:\n%s", out)
	}
}

// A child-contained marker asserts M1 containment; presented to
// a full-mode (uncontained) shell it is void and the detected
// form is denied — never run unbound without containment.
func TestSandboxFullModeChildMarkerVoid(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	writeFile(t, filepath.Join(dir, "clean.py"), "print('clean')\n")
	tool := &shellExecTool{
		sandboxCfg: sandbox.Config{Enabled: true, Root: dir},
		mode:       accessmode.Full,
	}
	if _, _, err := tool.verifyEgressIdentity(childMarkerCtx(t, "python3 clean.py"), "python3 clean.py"); err == nil {
		t.Fatal("child-contained marker accepted by full-mode shell; want void/deny")
	}
}

// Gate-time identity binding resolves scripts in the view the
// shell will actually use: host home in full, /work in default.
func TestSandboxFullModeGateResolverHostView(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	hostHash := writeFile(t, filepath.Join(home, "clean.py"), "print('host')\n")
	root := filepath.Join(t.TempDir(), "root")
	if err := os.MkdirAll(filepath.Join(root, "work"), 0o755); err != nil {
		t.Fatal(err)
	}
	workHash := writeFile(t, filepath.Join(root, "work", "clean.py"), "print('work')\n")
	cfg := sandbox.Config{Enabled: true, Root: root}
	args := shellArgs("python3 ~/clean.py")
	forms := security.DetectEgress("python3 ~/clean.py").Forms

	fullID, err := NewEgressIdentityResolver(cfg, accessmode.Full)("shell_exec", args, forms)
	if err != nil {
		t.Fatalf("full resolver: %v", err)
	}
	if len(fullID.Scripts) != 1 || fullID.Scripts[0].Hash != hostHash {
		t.Fatalf("full resolver bound %+v, want host script hash %s", fullID.Scripts, hostHash)
	}
	defID, err := NewEgressIdentityResolver(cfg, accessmode.Default)("shell_exec", args, forms)
	if err != nil {
		t.Fatalf("default resolver: %v", err)
	}
	if len(defID.Scripts) != 1 || defID.Scripts[0].Hash != workHash {
		t.Fatalf("default resolver bound %+v, want /work script hash %s", defID.Scripts, workHash)
	}
}

// The one shared decision: only explicit full disables the
// sandbox; the fallback opt-in is never flipped by mode.
func TestEffectiveSandboxConfig214(t *testing.T) {
	on := sandbox.Config{Enabled: true, Root: "/x"}
	for _, mode := range []accessmode.Mode{accessmode.Default, "", "bogus"} {
		if got := effectiveSandboxConfig(on, mode); got != on {
			t.Errorf("mode %q: effective = %+v, want unchanged %+v", mode, got, on)
		}
	}
	got := effectiveSandboxConfig(on, accessmode.Full)
	if got.Enabled {
		t.Error("full: sandbox must be explicitly off")
	}
	if got.AllowUnsandboxedFallback {
		t.Error("full: allow_unsandboxed_fallback must never be silently enabled")
	}
	if got.Root != on.Root {
		t.Errorf("full: root changed %q -> %q, want preserved", on.Root, got.Root)
	}
	off := sandbox.Config{Enabled: false}
	if got := effectiveSandboxConfig(off, accessmode.Full); got.Enabled {
		t.Error("full + already-off sandbox must stay off")
	}
	// Execute seam agrees via the tool helper.
	tool := &shellExecTool{sandboxCfg: on, mode: accessmode.Full}
	if tool.effectiveSandbox().Enabled {
		t.Error("tool.effectiveSandbox in full must be disabled")
	}
}
