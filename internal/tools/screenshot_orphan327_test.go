package tools

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// r327: screenshot defaultExecCmd had Setpgid + Cancel(group kill) +
// WaitDelay, but Cancel only fires while the direct child is still
// running. A capture/probe helper that forks a grandchild and exits
// first orphaned it: pipe-holding after the WaitDelay bound,
// pipe-detached on a clean return. No caller (backend probe/capture,
// xdotool, loginctl, AT-SPI import probe) has a legitimate surviving
// descendant, so the group must be killed unconditionally after Run.

func TestDefaultExecCmdKillsPipeHoldingGrandchild327(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "grandchild-alive")
	start := time.Now()
	// Direct child exits at once; grandchild inherits the stdout
	// pipe and holds it. WaitDelay bounds Run at ~2s; the
	// grandchild must be dead afterwards, not orphaned.
	_, err := defaultExecCmd(context.Background(), "sh", "-c",
		`(sleep 3; touch "$1") >&1 & exit 0`, "sh", marker)
	elapsed := time.Since(start)
	if err == nil {
		t.Fatalf("pipe-holding grandchild returned nil error after %v, want ErrWaitDelay refusal", elapsed)
	}
	if elapsed > 2800*time.Millisecond {
		t.Fatalf("defaultExecCmd blocked %v (want ~2s WaitDelay bound), err=%v", elapsed, err)
	}
	if wait := 4*time.Second - time.Since(start); wait > 0 {
		time.Sleep(wait)
	}
	if _, statErr := os.Stat(marker); statErr == nil {
		t.Fatalf("pipe-holding grandchild survived orphaned (marker created), err=%v", err)
	}
}

func TestDefaultExecCmdKillsPipeDetachedGrandchild327(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "grandchild-alive")
	start := time.Now()
	out, err := defaultExecCmd(context.Background(), "sh", "-c",
		`printf hello; (sleep 1; touch "$1") >/dev/null 2>&1 & exit 0`, "sh", marker)
	if err != nil {
		t.Fatalf("detached-grandchild exec err = %v, want nil", err)
	}
	if !strings.Contains(out, "hello") {
		t.Fatalf("detached-grandchild exec out = %q, want hello preserved", out)
	}
	if wait := 1800*time.Millisecond - time.Since(start); wait > 0 {
		time.Sleep(wait)
	}
	if _, statErr := os.Stat(marker); statErr == nil {
		t.Fatal("pipe-detached grandchild survived orphaned (marker created)")
	}
}

func TestDefaultExecCmdNormalOutput327(t *testing.T) {
	out, err := defaultExecCmd(context.Background(), "sh", "-c", "printf 'a\\n'; printf 'b\\n' >&2")
	if err != nil || out != "a\nb\n" {
		t.Fatalf("normal exec = %q, %v; want %q, nil", out, err, "a\nb\n")
	}
}
