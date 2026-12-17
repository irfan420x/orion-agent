package tools

// r334 lane B: AT-SPI set-text helper (atspi_settext308.go)
// killed its process group only on hctx timeout, with no
// WaitDelay and no post-Wait kill — the last WaitDelay-less
// browser/desktop actuation helper (ground r326, input
// r320/r332, launch scan r333 all fixed). A helper exiting
// first orphaned a pipe-detached grandchild on a clean
// verified return, and a pipe-holding grandchild blocked
// Wait until the full 10s groundHelperTimeout, losing a
// valid result as "timed out". The one-shot set-text helper
// has no legitimate surviving descendant.

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// fakeSetTextTool: a fake python3 first on PATH ignores the
// installed helper argv, runs body (which may spawn a
// grandchild), and the tool's homeDir is the temp dir so
// installEmbeddedHelper writes there, never the real home.
func fakeSetTextTool(t *testing.T, body string) (*inputTool, string) {
	t.Helper()
	dir := t.TempDir()
	pidFile := filepath.Join(dir, "grandchild.pid")
	script := filepath.Join(dir, "python3")
	full := "#!/bin/sh\ncat >/dev/null\n" +
		strings.ReplaceAll(body, "PIDFILE", pidFile) + "\n"
	if err := os.WriteFile(script, []byte(full), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	tool := &inputTool{homeDir: func() (string, error) { return dir, nil }}
	return tool, pidFile
}

func assertSetTextGrandchildDead334(t *testing.T, pidFile string) {
	t.Helper()
	pid, alive := pidAlive320(t, pidFile)
	if alive {
		_ = syscall.Kill(pid, syscall.SIGKILL)
		t.Fatalf("grandchild %d orphaned after set-text helper exited first", pid)
	}
}

func TestSetTextDetachedGrandchildKilled334(t *testing.T) {
	tool, pidFile := fakeSetTextTool(t,
		"sleep 4 >/dev/null 2>&1 & echo $! > PIDFILE\n"+
			`echo '{"verified":true,"set_runes":3,"readback_runes":3}'`)
	res, err := tool.defaultRunAtspiSetText(context.Background(),
		atspiSetTextRequest{Role: "text", Name: "Search", Text: "abc"})
	if err != nil {
		t.Fatalf("clean set-text return: %v", err)
	}
	if !res.Verified || res.SetRunes != 3 || res.ReadBackRunes != 3 {
		t.Fatalf("verified result lost: %+v", res)
	}
	assertSetTextGrandchildDead334(t, pidFile)
}

func TestSetTextPipeHoldingGrandchildBounded334(t *testing.T) {
	tool, pidFile := fakeSetTextTool(t,
		"sleep 8 & echo $! > PIDFILE\n"+
			`echo '{"verified":true,"set_runes":3,"readback_runes":3}'`)
	start := time.Now()
	_, err := tool.defaultRunAtspiSetText(context.Background(),
		atspiSetTextRequest{Role: "text", Name: "Search", Text: "abc"})
	elapsed := time.Since(start)
	// Pipe-holding grandchild: honest error (WaitDelay), but
	// bounded by WaitDelay, not the full 10s helper timeout,
	// and the grandchild must not survive.
	if err == nil {
		t.Fatal("pipe-holding grandchild: want error, got nil")
	}
	if elapsed >= groundHelperTimeout {
		t.Fatalf("set-text blocked %v, want bounded below %v timeout", elapsed, groundHelperTimeout)
	}
	assertSetTextGrandchildDead334(t, pidFile)
}

func TestSetTextVerbatimReasonPreserved334(t *testing.T) {
	tool, _ := fakeSetTextTool(t,
		"echo 'refusing credential field' >&2\nexit 3")
	_, err := tool.defaultRunAtspiSetText(context.Background(),
		atspiSetTextRequest{Role: "password text", Name: "Password", Text: "abc"})
	if err == nil || !strings.Contains(err.Error(), "refusing credential field") {
		t.Fatalf("verbatim helper reason lost: %v", err)
	}
}
