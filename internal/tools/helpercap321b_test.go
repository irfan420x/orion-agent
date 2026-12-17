package tools

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// r321b: desktop helper/query children must be output-bounded and
// group-killed, like screenshot defaultExecCmd and inputkill320b.

func TestRunHelperProcessRefusesOversizedStdout321b(t *testing.T) {
	out, err := runHelperProcess(context.Background(), "sh",
		[]string{"-c", "head -c 5242880 /dev/zero | tr '\\0' x"}, 10*time.Second)
	if err == nil {
		t.Fatalf("oversized helper stdout accepted: %d bytes, want refusal", len(out))
	}
	if out != nil {
		t.Fatalf("refused helper returned %d bytes, want nil (never parse a prefix)", len(out))
	}
}

func TestRunHelperProcessSmallStdout321b(t *testing.T) {
	out, err := runHelperProcess(context.Background(), "sh",
		[]string{"-c", "printf hello"}, 5*time.Second)
	if err != nil || string(out) != "hello" {
		t.Fatalf("small helper output = %q, %v; want hello, nil", out, err)
	}
}

func TestLaunchRunQueryRefusesOversizedStdout321b(t *testing.T) {
	out, err := launchRunQuery(context.Background(), "sh", "-c",
		"head -c 2097152 /dev/zero | tr '\\0' x")
	if err == nil {
		t.Fatalf("oversized query stdout accepted: %d bytes, want refusal", len(out))
	}
	if out != "" {
		t.Fatalf("refused query returned %d bytes, want empty", len(out))
	}
}

func TestLaunchRunQueryKillsPipeHoldingGrandchild321b(t *testing.T) {
	// r326 (Vega 9ab3c7db): elapsed alone proved only the WaitDelay
	// bound, not death — Cancel never fires when the direct child
	// exits first, so the grandchild survived orphaned. Marker
	// probe: the grandchild touches the marker at 3s iff alive.
	marker := filepath.Join(t.TempDir(), "grandchild-alive")
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	start := time.Now()
	// Direct child exits at once; the grandchild inherits the
	// stdout pipe and holds it. Bare CommandContext + Output()
	// blocks on pipe EOF long past the deadline.
	_, err := launchRunQuery(ctx, "sh", "-c", `(sleep 3; touch "$1") >&1 & exit 0`, "sh", marker)
	elapsed := time.Since(start)
	if elapsed > 3*time.Second {
		t.Fatalf("query blocked %v past 300ms deadline (pipe-holding grandchild not group-killed), err=%v", elapsed, err)
	}
	// Wait past the grandchild's 3s wake time, then it must be dead.
	if wait := 4*time.Second - time.Since(start); wait > 0 {
		time.Sleep(wait)
	}
	if _, statErr := os.Stat(marker); statErr == nil {
		t.Fatalf("pipe-holding grandchild survived orphaned (marker created), err=%v", err)
	}
}

func TestLaunchRunQueryKillsPipeDetachedGrandchild326(t *testing.T) {
	// r326: success path too — child exits 0 at once, grandchild
	// detached from the pipe, so Run returns nil immediately.
	// The group must still be killed before return; a query
	// helper has no legitimate surviving descendant.
	marker := filepath.Join(t.TempDir(), "grandchild-alive")
	start := time.Now()
	_, err := launchRunQuery(context.Background(), "sh", "-c",
		`(sleep 1; touch "$1") >/dev/null 2>&1 & exit 0`, "sh", marker)
	if err != nil {
		t.Fatalf("detached-grandchild query err = %v, want nil", err)
	}
	if wait := 1800*time.Millisecond - time.Since(start); wait > 0 {
		time.Sleep(wait)
	}
	if _, statErr := os.Stat(marker); statErr == nil {
		t.Fatal("pipe-detached grandchild survived orphaned (marker created)")
	}
}

func TestRunHelperProcessKillsPipeHoldingGrandchild326(t *testing.T) {
	// r326 same class in ground helper: exit-first pipe-holder
	// blocked Wait until pipe EOF / full timeout and, detached,
	// was orphaned. WaitDelay bounds the wait at ~2s (timeout
	// here is 10s) and the group kill must leave it dead.
	marker := filepath.Join(t.TempDir(), "grandchild-alive")
	start := time.Now()
	_, err := runHelperProcess(context.Background(), "sh",
		[]string{"-c", `(sleep 3; touch "$1") >&1 & exit 0`, "sh", marker}, 10*time.Second)
	elapsed := time.Since(start)
	if err == nil {
		t.Fatalf("helper with pipe-holding grandchild returned nil error after %v, want refusal", elapsed)
	}
	if elapsed > 2800*time.Millisecond {
		t.Fatalf("helper blocked %v (want ~2s WaitDelay bound, not pipe EOF/full timeout), err=%v", elapsed, err)
	}
	if wait := 4*time.Second - time.Since(start); wait > 0 {
		time.Sleep(wait)
	}
	if _, statErr := os.Stat(marker); statErr == nil {
		t.Fatalf("helper grandchild survived orphaned (marker created), err=%v", err)
	}
}

func TestLaunchRunQuerySmallStdout321b(t *testing.T) {
	out, err := launchRunQuery(context.Background(), "sh", "-c", "printf 'a\\nb\\n'")
	if err != nil || !strings.Contains(out, "a") {
		t.Fatalf("small query output = %q, %v; want lines, nil", out, err)
	}
}
