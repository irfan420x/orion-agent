package tools

// r295 browser-first: the r286 no-relaunch guard after an unknown
// terminal state must be shared across launchTool instances. The
// registry launch tool and the browser auto/navigate fallback are
// different instances; with per-instance guard state the relaunch
// loop just alternates paths (launch unknown -> browser auto
// relaunches -> launch relaunches).

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

// Production instances share one guard: every newLaunchTool points
// at the same package-level state, so the registry tool, the
// browser fallback (fresh or shared instance) and any future
// constructor all honour an unknown recorded by another path.
func TestLaunchGuardSharedAcrossProductionInstances295(t *testing.T) {
	a, b := newLaunchTool(), newLaunchTool()
	if a.guard == nil || b.guard == nil {
		t.Fatalf("production launchTool has nil guard: a=%v b=%v", a.guard, b.guard)
	}
	if a.guard != b.guard {
		t.Fatalf("production launchTool instances have separate guards %p vs %p; cross-path relaunch loop stays open", a.guard, b.guard)
	}
}

// Behavioural seam: unknown terminal state recorded through one
// instance refuses the same kind+target through another instance
// sharing the guard, with no second start; a different target is
// unaffected.
func TestLaunchNoRelaunchAcrossInstances295(t *testing.T) {
	shared := &launchUnknownGuardState{}
	a, startsA := urlHandlerTool("/usr/bin/xdg-open %U", "/usr/lib/opera/opera")
	a.guard = shared
	b, startsB := urlHandlerTool("/usr/bin/xdg-open %U", "/usr/lib/opera/opera")
	b.guard = shared

	msg := launchExec(t, a, "https://example.com/guard295", "url")
	if !strings.Contains(msg, "terminal state: unknown") {
		t.Fatalf("first launch not unknown terminal state: %q", msg)
	}
	if *startsA != 1 {
		t.Fatalf("first launch starts=%d, want 1", *startsA)
	}

	args, _ := json.Marshal(map[string]any{"target": "https://example.com/guard295", "kind": "url", "wait_ms": 250})
	_, err := b.Execute(context.Background(), args)
	if err == nil {
		t.Fatalf("cross-instance relaunch after unknown succeeded, want code refusal")
	}
	if *startsB != 0 {
		t.Fatalf("cross-instance relaunch started a candidate: starts=%d", *startsB)
	}
	for _, want := range []string{"terminal state: unknown", "not relaunching"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("refusal %q missing %q", err.Error(), want)
		}
	}

	// Different target through the second instance still launches.
	_ = launchExec(t, b, "https://example.org/guard295", "url")
	if *startsB != 1 {
		t.Fatalf("different target starts=%d, want 1", *startsB)
	}
}
