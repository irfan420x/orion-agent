package tools

// r333 lane A: scanAtspiWindows (r291 launch-verify AT-SPI
// windows scan) killed the helper process group only on ctx
// timeout, with no WaitDelay and no post-Wait kill — the
// residual named next in r332B census. A helper exiting first
// orphaned a pipe-detached grandchild on a clean scan, and a
// pipe-holding grandchild blocked Wait until the 3s timeout
// (valid windows lost as unavailable). Same class as ground /
// launch-query r326. The one-shot enumeration helper has no
// legitimate surviving descendant.

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

// fakeAtspiScanTool: lookPath seam returns a shell script as
// "python3"; the script ignores the helper argv, spawns the
// grandchild described by spawn, then prints one window.
func fakeAtspiScanTool(t *testing.T, spawn string) (*launchTool, string) {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	pidFile := filepath.Join(dir, "grandchild.pid")
	script := filepath.Join(dir, "fake-python3")
	body := "#!/bin/sh\n" + spawn + " & echo $! > " + pidFile + "\n" +
		`echo '{"windows":[{"title":"Downloads","app":"org.gnome.Nautilus","role":"frame"}]}'` + "\n"
	if err := os.WriteFile(script, []byte(body), 0o700); err != nil {
		t.Fatal(err)
	}
	lt := &launchTool{lookPath: func(string) (string, error) { return script, nil }}
	return lt, pidFile
}

func assertScanGrandchildDead333(t *testing.T, pidFile string) {
	t.Helper()
	pid, alive := pidAlive320(t, pidFile)
	if alive {
		_ = syscall.Kill(pid, syscall.SIGKILL)
		t.Fatalf("grandchild %d orphaned after AT-SPI scan helper exited first", pid)
	}
}

func TestLaunchAtspiScanDetachedGrandchildKilled333(t *testing.T) {
	lt, pidFile := fakeAtspiScanTool(t, "sleep 4 >/dev/null 2>&1")
	wins, ok := lt.scanAtspiWindows()
	if !ok || len(wins) != 1 || wins[0].Title != "Downloads" {
		t.Fatalf("clean scan lost: ok=%v wins=%+v", ok, wins)
	}
	assertScanGrandchildDead333(t, pidFile)
}

func TestLaunchAtspiScanPipeHoldingGrandchildKilled333(t *testing.T) {
	lt, pidFile := fakeAtspiScanTool(t, "sleep 8")
	start := time.Now()
	_, ok := lt.scanAtspiWindows()
	elapsed := time.Since(start)
	// Pipe-holding grandchild: honest unavailable (WaitDelay
	// error), bounded by WaitDelay not the full 3s timeout,
	// and the grandchild must not survive.
	if ok {
		t.Fatal("pipe-holding grandchild: want unavailable, got ok")
	}
	if elapsed >= launchAtspiTimeout {
		t.Fatalf("scan blocked %v, want bounded below %v timeout", elapsed, launchAtspiTimeout)
	}
	assertScanGrandchildDead333(t, pidFile)
}
