package tools

// r332 lane B: input ydotool/KWin children that exit first must
// not orphan grandchildren. armInputGroupKill (r320) kills the
// group only on context cancel, which never fires once the
// direct child has exited: pipe-detached grandchildren orphan
// on a clean return, pipe-holding ones survive WaitDelay
// expiry. Same class as screenshot r327 / atspiorphan331b.
// Neither caller has a legitimate surviving descendant.

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func assertGrandchildDead332(t *testing.T, pidFile string) {
	t.Helper()
	pid, alive := pidAlive320(t, pidFile)
	if alive {
		_ = syscall.Kill(pid, syscall.SIGKILL)
		t.Fatalf("grandchild %d orphaned after direct child exited first", pid)
	}
}

func TestInputYdotoolDetachedGrandchildKilled332(t *testing.T) {
	dir := t.TempDir()
	pidFile := filepath.Join(dir, "grandchild.pid")
	tool := &inputTool{lookPath: func(string) (string, error) { return "/bin/sh", nil }}
	out, err := tool.defaultYdotool(context.Background(), "", "-c",
		"sleep 4 >/dev/null 2>&1 & echo $! > "+pidFile+"; echo ok")
	if err != nil {
		t.Fatalf("clean ydotool return: %v (output %q)", err, out)
	}
	if !strings.Contains(out, "ok") {
		t.Fatalf("normal output lost: %q", out)
	}
	assertGrandchildDead332(t, pidFile)
}

func TestInputYdotoolPipeHoldingGrandchildKilled332(t *testing.T) {
	dir := t.TempDir()
	pidFile := filepath.Join(dir, "grandchild.pid")
	tool := &inputTool{lookPath: func(string) (string, error) { return "/bin/sh", nil }}
	// Grandchild inherits the stdout pipe: WaitDelay expiry
	// returns ErrWaitDelay, but the grandchild must not survive.
	_, err := tool.defaultYdotool(context.Background(), "", "-c",
		"sleep 8 & echo $! > "+pidFile+"; echo ok")
	if err == nil {
		t.Fatal("pipe-holding grandchild: want WaitDelay error, got nil")
	}
	assertGrandchildDead332(t, pidFile)
}

func TestInputKWinDetachedGrandchildKilled332(t *testing.T) {
	dir := t.TempDir()
	pidFile := filepath.Join(dir, "grandchild.pid")
	helper := filepath.Join(dir, "kwin.py")
	script := fmt.Sprintf("import subprocess\n"+
		"p=subprocess.Popen(['sleep','4'],stdout=subprocess.DEVNULL,stderr=subprocess.DEVNULL)\n"+
		"open(%q,'w').write(str(p.pid))\n"+
		"print('{\"cursor\":{\"x\":1,\"y\":2}}')\n", pidFile)
	if err := os.WriteFile(helper, []byte(script), 0o600); err != nil {
		t.Fatal(err)
	}
	tool := &inputTool{}
	out, err := tool.defaultRunKWinHelper(context.Background(), helper)
	if err != nil {
		t.Fatalf("clean KWin helper return: %v", err)
	}
	if !strings.Contains(string(out), `"cursor"`) {
		t.Fatalf("normal output lost: %s", out)
	}
	assertGrandchildDead332(t, pidFile)
}

func TestInputKWinPipeHoldingGrandchildKilled332(t *testing.T) {
	dir := t.TempDir()
	pidFile := filepath.Join(dir, "grandchild.pid")
	helper := filepath.Join(dir, "kwin.py")
	script := fmt.Sprintf("import subprocess\n"+
		"p=subprocess.Popen(['sleep','8'])\n"+
		"open(%q,'w').write(str(p.pid))\n"+
		"print('{\"cursor\":{\"x\":1,\"y\":2}}',flush=True)\n", pidFile)
	if err := os.WriteFile(helper, []byte(script), 0o600); err != nil {
		t.Fatal(err)
	}
	tool := &inputTool{}
	_, err := tool.defaultRunKWinHelper(context.Background(), helper)
	if err == nil {
		t.Fatal("pipe-holding grandchild: want WaitDelay error, got nil")
	}
	assertGrandchildDead332(t, pidFile)
}
