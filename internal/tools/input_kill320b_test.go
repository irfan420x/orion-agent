package tools

// r320 lane B: input ydotool/KWin children must die as a process
// group on timeout/cancel (screenshot/ground/atspi pattern), and
// KWin oracle stdout must be bounded. Bare CommandContext kills
// only the direct child; a pipe-holding grandchild (journalctl
// under the KWin helper) then blocks Run past the deadline and
// is orphaned.

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func pidAlive320(t *testing.T, pidFile string) (int, bool) {
	t.Helper()
	raw, err := os.ReadFile(pidFile)
	if err != nil {
		t.Fatalf("read grandchild pid file: %v", err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil || pid <= 0 {
		t.Fatalf("bad grandchild pid %q", raw)
	}
	// Group SIGKILL is delivered before Run returns (pipes
	// closed), but the reparented corpse may sit as a zombie
	// until init reaps it; poll briefly instead of racing it.
	for i := 0; i < 40 && syscall.Kill(pid, 0) == nil; i++ {
		time.Sleep(50 * time.Millisecond)
	}
	return pid, syscall.Kill(pid, 0) == nil
}

func TestInputKWinHelperGroupKill320(t *testing.T) {
	dir := t.TempDir()
	pidFile := filepath.Join(dir, "grandchild.pid")
	helper := filepath.Join(dir, "kwin.py")
	script := fmt.Sprintf("import subprocess,time\n"+
		"p=subprocess.Popen(['sleep','4'])\n"+
		"open(%q,'w').write(str(p.pid))\n"+
		"time.sleep(4)\n", pidFile)
	if err := os.WriteFile(helper, []byte(script), 0o600); err != nil {
		t.Fatal(err)
	}
	tool := &inputTool{}
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := tool.defaultRunKWinHelper(ctx, helper)
	elapsed := time.Since(start)
	if err == nil {
		t.Fatal("timed-out KWin helper returned nil error")
	}
	if elapsed > 2*time.Second {
		t.Fatalf("KWin helper blocked %v past 300ms deadline (pipe-holding grandchild)", elapsed)
	}
	pid, alive := pidAlive320(t, pidFile)
	if alive {
		_ = syscall.Kill(pid, syscall.SIGKILL)
		t.Fatalf("grandchild %d orphaned after KWin helper timeout", pid)
	}
}

func TestInputYdotoolGroupKill320(t *testing.T) {
	dir := t.TempDir()
	pidFile := filepath.Join(dir, "grandchild.pid")
	tool := &inputTool{lookPath: func(string) (string, error) { return "/bin/sh", nil }}
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := tool.defaultYdotool(ctx, "", "-c",
		"sleep 4 & echo $! > "+pidFile+"; wait")
	elapsed := time.Since(start)
	if err == nil {
		t.Fatal("timed-out ydotool returned nil error")
	}
	if elapsed > 2*time.Second {
		t.Fatalf("ydotool blocked %v past 300ms deadline (pipe-holding grandchild)", elapsed)
	}
	pid, alive := pidAlive320(t, pidFile)
	if alive {
		_ = syscall.Kill(pid, syscall.SIGKILL)
		t.Fatalf("grandchild %d orphaned after ydotool timeout", pid)
	}
}

func TestInputKWinHelperStdoutCap320(t *testing.T) {
	dir := t.TempDir()
	helper := filepath.Join(dir, "spew.py")
	if err := os.WriteFile(helper,
		[]byte("import sys\nsys.stdout.write('x'*(2*1024*1024))\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	tool := &inputTool{}
	out, err := tool.defaultRunKWinHelper(context.Background(), helper)
	if err == nil {
		t.Fatalf("spewing KWin helper accepted: %d bytes, want cap error", len(out))
	}
	if !strings.Contains(err.Error(), "exceed") {
		t.Fatalf("cap error should name the bound, got: %v", err)
	}
	if len(out) > 1024*1024 {
		t.Fatalf("returned %d bytes past cap", len(out))
	}
}

func TestInputKWinHelperNormalOutput320(t *testing.T) {
	dir := t.TempDir()
	helper := filepath.Join(dir, "ok.py")
	if err := os.WriteFile(helper,
		[]byte("print('{\"cursor\":{\"x\":1,\"y\":2}}')\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	tool := &inputTool{}
	out, err := tool.defaultRunKWinHelper(context.Background(), helper)
	if err != nil {
		t.Fatalf("normal KWin helper: %v", err)
	}
	if !strings.Contains(string(out), `"cursor"`) {
		t.Fatalf("normal output lost: %s", out)
	}
}
