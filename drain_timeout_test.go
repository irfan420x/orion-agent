// drain_timeout_test.go — F-A17-17 residual (rc24): pin the drain
// bound at 30s in BOTH entrypoints.
//
// cmd/oriond/main.go and cmd/orion/main.go are package main in
// different binaries, so no cross-package import can share the
// constant; the two `const drainTimeout` declarations are kept in
// sync only by their cross-reference comments. This test reads both
// source files and asserts both declare the same value, so changing
// one without the other fails loudly instead of silently reopening
// the 10s-vs-30s disagreement rc23 fixed.
//
// The test parses the declarations (it does not execute either
// binary), so it is cheap and has no effect on the live daemon.
package orion_test

import (
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"
)

// drainTimeoutDecl matches `const drainTimeout = <n> * time.<Unit>`
// and captures the number and the time unit.
var drainTimeoutDecl = regexp.MustCompile(
	`const\s+drainTimeout\s*=\s*(\d+)\s*\*\s*time\.(Second|Millisecond|Minute|Hour)`)

// stripFullLineComments drops lines whose first non-space bytes are
// "//" so the pin cannot pass on a comment mention (pollerlock1176,
// same pattern as the dlopen1175 union pin). Trailing inline comments
// are not stripped.
func stripFullLineComments(src string) string {
	lines := strings.Split(src, "\n")
	kept := lines[:0]
	for _, line := range lines {
		if strings.HasPrefix(strings.TrimSpace(line), "//") {
			continue
		}
		kept = append(kept, line)
	}
	return strings.Join(kept, "\n")
}

// drainWiringPin is one exact-count wiring leg: substr must occur
// exactly count times in comment-stripped source.
type drainWiringPin struct {
	substr string
	count  int
}

func drainTimeoutFromFile(t *testing.T, path string, wiring []drainWiringPin) time.Duration {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	src := stripFullLineComments(string(raw))
	if n := len(drainTimeoutDecl.FindAllString(src, -1)); n != 1 {
		t.Fatalf("%s: want exactly 1 `const drainTimeout` declaration, found %d", path, n)
	}
	m := drainTimeoutDecl.FindStringSubmatch(src)
	if m == nil {
		t.Fatalf("%s: no `const drainTimeout = <n> * time.<Unit>` declaration found — "+
			"the drain bound must stay a single named const in each entrypoint", path)
	}
	n, err := strconv.Atoi(string(m[1]))
	if err != nil {
		t.Fatalf("%s: drainTimeout number %q is not an integer: %v", path, m[1], err)
	}
	var unit time.Duration
	switch string(m[2]) {
	case "Millisecond":
		unit = time.Millisecond
	case "Second":
		unit = time.Second
	case "Minute":
		unit = time.Minute
	case "Hour":
		unit = time.Hour
	}
	// The const must also bound the wait: a declaration nothing
	// uses is a dead pin. pollerlock855 wired every shutdown path
	// as one shared deadline — time.Now().Add(drainTimeout) with
	// Drain(remaining)/WaitTurns(remaining) bounded by the same
	// budget. Pin each leg with an exact count over
	// comment-stripped source (pollerlock1176): the drainpin868
	// Contains form passed on a comment mention, never required
	// the WaitTurns tail-join, and counted cmd/oriond's two paths
	// once, so dropping a leg stayed green.
	for _, pin := range wiring {
		if got := strings.Count(src, pin.substr); got != pin.count {
			t.Errorf("%s: wiring leg %q occurs %d times, want exactly %d — "+
				"drainTimeout must bound Drain+WaitTurns under one shared "+
				"deadline in every shutdown path", path, pin.substr, got, pin.count)
		}
	}
	return time.Duration(n) * unit
}

func TestDrainTimeoutEqualAcrossEntrypoints(t *testing.T) {
	root := installTestRepoRoot(t)
	oriond := filepath.Join(root, "cmd", "oriond", "main.go")
	orion := filepath.Join(root, "cmd", "orion", "main.go")

	// cmd/oriond has ONE shutdown sequence (F16 daemonShutdown)
	// shared by all three exits — poll exit, /restart and SIGTERM —
	// so drainTimeout is wired once as its timeout, Drain and
	// WaitTurns share its remaining-budget closure, and each of the
	// three branches must call shutdown.run (dropping a branch back
	// to a bare return fails the exact count).
	dOriond := drainTimeoutFromFile(t, oriond, []drainWiringPin{
		{"drainTimeout,", 1},
		{"pollJoinBound,", 1},
		{"shutdown.run(", 3},
		{"s.drain(remaining())", 1},
		{"s.waitTurns(remaining())", 1},
	})
	dOrion := drainTimeoutFromFile(t, orion, []drainWiringPin{
		{"Add(drainTimeout)", 1},
		{".Drain(remaining())", 1},
		{".WaitTurns(remaining())", 1},
	})

	if dOriond != dOrion {
		t.Fatalf("drainTimeout disagrees: cmd/oriond/main.go=%s, cmd/orion/main.go=%s — "+
			"change BOTH entrypoints together (F-A17-17)", dOriond, dOrion)
	}
	if dOriond != 30*time.Second {
		t.Fatalf("drainTimeout is %s, want 30s in both entrypoints — 30s is the "+
			"F-A10-5 margin that keeps a turn from racing transcript/memory "+
			"writes during teardown; if the bound must change, change it in "+
			"both files and update this test with the reason", dOriond)
	}
}
