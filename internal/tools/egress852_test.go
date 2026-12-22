package tools

// egress852 (P0 finding 4, shell/egress): the deny, env-scrub,
// fallback-permission and warning legs separated, in normal and
// full modes. No destructive fixture is ever handed to Execute:
// the denylist leg is checked at the pure seam, and denied runs
// use a marker file to prove the command never ran.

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

// Denied means not run: catastrophic denylist holds in both
// modes (pure check), and a refused Execute leaves no marker.
func TestEgress852DeniedNotRunBothModes(t *testing.T) {
	for _, mode := range []accessmode.Mode{accessmode.Default, accessmode.Full} {
		if !security.IsBlockedCommandMode("rm -rf /", mode) {
			t.Errorf("mode %q: catastrophic command not hard-blocked", mode)
		}
	}
	marker := filepath.Join(t.TempDir(), "ran.txt")
	tool := &shellExecTool{sandboxCfg: unusableSandboxCfg()}
	if _, err := tool.Execute(context.Background(), mustJSON(t, map[string]any{
		"command": fmt.Sprintf("echo ran > %q", marker),
	})); err == nil {
		t.Fatal("default mode, unestablishable sandbox: want refusal")
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatal("denied command ran: marker exists")
	}
}

// Approved child never sees a synthetic secret marker, normal or
// full; full still keeps ordinary owner session variables.
func TestEgress852MarkerAbsentApprovedChildBothModes(t *testing.T) {
	t.Setenv("ORION_EGRESS852_API_KEY", "synthetic-marker-852")
	t.Setenv("EGRESS852_SESSION", "kept-852")
	for _, mode := range []accessmode.Mode{accessmode.Default, accessmode.Full} {
		tool := &shellExecTool{mode: mode}
		out, err := tool.Execute(context.Background(), mustJSON(t, map[string]any{
			"command": `echo "key=${ORION_EGRESS852_API_KEY:-absent} session=${EGRESS852_SESSION:-absent}"`,
		}))
		if err != nil {
			t.Fatalf("mode %q: Execute: %v", mode, err)
		}
		if !strings.Contains(out, "key=absent") || strings.Contains(out, "synthetic-marker-852") {
			t.Errorf("mode %q: secret marker reached child:\n%s", mode, out)
		}
		if mode.Full() && !strings.Contains(out, "session=kept-852") {
			t.Errorf("full mode: owner session var dropped:\n%s", out)
		}
	}
}

// Fallback needs the explicit opt-in: without it the run is
// refused and never executes; with it the warning names
// egress/script, heuristic, not containment.
func TestEgress852FallbackNeedsOptInAndWarning(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "ran.txt")
	denied := &shellExecTool{sandboxCfg: unusableSandboxCfg()}
	if _, err := denied.Execute(context.Background(), mustJSON(t, map[string]any{
		"command": fmt.Sprintf("echo ran > %q", marker),
	})); err == nil {
		t.Fatal("fallback without opt-in: want refusal")
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatal("fallback without opt-in ran: marker exists")
	}
	allowed := &shellExecTool{sandboxCfg: sandbox.Config{
		Enabled: true, Root: "/proc/orion-sandbox-test", AllowUnsandboxedFallback: true,
	}}
	out, err := allowed.Execute(context.Background(), mustJSON(t, map[string]any{
		"command": "echo fallback-852",
	}))
	if err != nil {
		t.Fatalf("fallback with opt-in: %v", err)
	}
	for _, want := range []string{"[warning: sandbox", "egress/script", "heuristic", "not containment"} {
		if !strings.Contains(out, want) {
			t.Errorf("fallback warning lacks %q:\n%s", want, out)
		}
	}
}
