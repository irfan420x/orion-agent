//go:build linux

package tools

// F-21 resource leg linux integration: real prlimit wrap.
// Bounded only (12 forks, capped, waited). Root bypasses
// RLIMIT_NPROC, so when the test binary runs as root the cap
// probe drops to nobody (65534) via SysProcAttr.Credential —
// the same non-root semantics the laptop daemon has.

import (
	"bufio"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestSpawnLimitPrlimitPidPgidExitPassthrough(t *testing.T) {
	prlimit, err := resolvePrlimitPath()
	if err != nil {
		t.Skipf("prlimit unavailable: %v", err)
	}
	if !strings.HasPrefix(prlimit, "/") {
		t.Fatalf("prlimit path %q is not absolute", prlimit)
	}
	// Exit passthrough with scrubbed (empty) PATH.
	cmd := exec.Command("/bin/sh", "-c", "exit 7")
	cmd.Env = []string{"PATH="}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	wrapSpawnLimit(cmd, prlimit, 2048)
	if err := cmd.Run(); err == nil {
		t.Fatalf("exit 7 run = nil error")
	} else if ee, ok := err.(*exec.ExitError); !ok || ee.ExitCode() != 7 {
		t.Fatalf("exit passthrough err = %v, want ExitError code 7", err)
	}
	// Pid/pgid identity: prlimit execs, so cmd.Process.Pid is the
	// shell itself and its pgid leader — Cancel's Kill(-pid)
	// semantics are unchanged.
	cmd = exec.Command("/bin/sh", "-c", "echo $$; sleep 5")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	wrapSpawnLimit(cmd, prlimit, 2048)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	line, err := bufio.NewReader(stdout).ReadString('\n')
	if err != nil {
		t.Fatalf("read shell pid: %v", err)
	}
	shellPid, _ := strconv.Atoi(strings.TrimSpace(line))
	if shellPid != cmd.Process.Pid {
		t.Errorf("shell pid %d != cmd.Process.Pid %d (prlimit must exec, not fork)", shellPid, cmd.Process.Pid)
	}
	if pgid, err := syscall.Getpgid(cmd.Process.Pid); err != nil || pgid != cmd.Process.Pid {
		t.Errorf("pgid = %d, %v; want leader %d", pgid, err, cmd.Process.Pid)
	}
	// Cancel path: SIGKILL to -pgid kills the tree.
	if err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL); err != nil {
		t.Fatalf("kill -pgid: %v", err)
	}
	err = cmd.Wait()
	ee, ok := err.(*exec.ExitError)
	if !ok || ee.ExitCode() != -1 { // signal-killed
		t.Fatalf("wait after pgid kill = %v, want signal-killed ExitError", err)
	}

	// Census entry 13 (S6): a failed prlimit lookup under a
	// hermetic PATH must not poison the process cache — once
	// PATH is restored, resolution must succeed. Shuffle order
	// decided this before the fix (Vega S4 seed 424242).
	t.Run("failed lookup is not cached", func(t *testing.T) {
		if _, err := os.Stat("/usr/bin/prlimit"); err != nil {
			t.Skip("/usr/bin/prlimit absent on this host")
		}
		origPath := os.Getenv("PATH")
		// prlimitpath1252: system fallback would resolve under the
		// hermetic PATH; disable it so the failure leg stays a
		// failure (fallback behaviour is pinned separately).
		origFallback := prlimitSystemPaths1252
		prlimitSystemPaths1252 = nil
		defer func() {
			_ = os.Setenv("PATH", origPath)
			prlimitSystemPaths1252 = origFallback
			resetPrlimitResolutionForTest()
		}()
		resetPrlimitResolutionForTest()
		if err := os.Setenv("PATH", t.TempDir()); err != nil {
			t.Fatal(err)
		}
		if _, err := resolvePrlimitPath(); err == nil {
			t.Fatal("resolve under empty PATH = nil error, want failure")
		}
		if err := os.Setenv("PATH", "/usr/bin:/bin"); err != nil {
			t.Fatal(err)
		}
		got, err := resolvePrlimitPath()
		if err != nil {
			t.Fatalf("resolve after PATH restored = %v (failed lookup was cached for process lifetime)", err)
		}
		if !strings.HasPrefix(got, "/") {
			t.Fatalf("prlimit path %q is not absolute", got)
		}
	})
}

func TestSpawnLimitCapBindsBoundedForks(t *testing.T) {
	prlimit, err := resolvePrlimitPath()
	if err != nil {
		t.Skipf("prlimit unavailable: %v", err)
	}
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 not installed")
	}
	uid := os.Getuid()
	cred := (*syscall.Credential)(nil)
	if uid == 0 {
		uid = 65534 // nobody: root bypasses NPROC
		cred = &syscall.Credential{Uid: 65534, Gid: 65534}
	}
	procs, err := scanProcTasks()
	if err != nil {
		t.Fatalf("scanProcTasks: %v", err)
	}
	baseline := baselineFromProcs(procs, os.Getpid(), uid)
	const budget = 8
	cap := baseline + budget
	script := "import os,time\n" +
		"ok=fail=0;kids=[]\n" +
		"for i in range(12):\n" +
		"    try:\n        pid=os.fork()\n" +
		"    except OSError:\n        fail+=1;continue\n" +
		"    if pid==0:\n        time.sleep(2);os._exit(0)\n" +
		"    ok+=1;kids.append(pid)\n" +
		"print(f'ok={ok} fail={fail}',flush=True)\n" +
		"for p in kids: os.waitpid(p,0)\n"
	cmd := exec.Command("/usr/bin/python3", "-c", script)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true, Credential: cred}
	wrapSpawnLimit(cmd, prlimit, cap)
	done := make(chan struct{})
	var out []byte
	var runErr error
	go func() { out, runErr = cmd.Output(); close(done) }()
	select {
	case <-done:
	case <-time.After(20 * time.Second):
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		t.Fatalf("bounded fork probe did not finish")
	}
	if runErr != nil {
		t.Fatalf("probe run: %v output %q", runErr, out)
	}
	var ok, fail int
	if _, err := fmt.Sscanf(strings.TrimSpace(string(out)), "ok=%d fail=%d", &ok, &fail); err != nil {
		t.Fatalf("parse probe output %q: %v", out, err)
	}
	// Slack: chain tasks (python itself) + scan->exec window.
	// Cap must bind (fail>0) without being too tight (ok>=budget-4).
	if ok > budget || fail < 4 || ok < budget-4 {
		t.Errorf("baseline=%d cap=%d ok=%d fail=%d, want ok in [%d,%d] fail>=4",
			baseline, cap, ok, fail, budget-4, budget)
	}
}
