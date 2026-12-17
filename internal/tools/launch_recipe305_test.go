package tools

// Round 305 lane A (Atlas launch-recipe order da0a4724, groq fail
// 16739f58): full access gets the intact desktop session env,
// child stderr/exit reason is captured bounded and surfaced, and
// a URL launch is ONE started attempt verified up to the cold-
// start wait — never a 6-method spawn loop.

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/irfan/orion/internal/accessmode"
)

func TestLaunchEnvModeFullKeepsSessionEnv(t *testing.T) {
	t.Setenv("DISPLAY", ":0")
	t.Setenv("WAYLAND_DISPLAY", "wayland-0")
	t.Setenv("XDG_CURRENT_DESKTOP", "ubuntu:GNOME")
	t.Setenv("DESKTOP_SESSION", "ubuntu")
	t.Setenv("ORION_RECIPE305_SECRET", "must-not-leak-in-default")
	full, _ := launchEnvMode(accessmode.Full)
	joined := "\n" + strings.Join(full, "\n") + "\n"
	for _, want := range []string{"DISPLAY=:0", "WAYLAND_DISPLAY=wayland-0",
		"XDG_CURRENT_DESKTOP=ubuntu:GNOME", "DESKTOP_SESSION=ubuntu",
		"ORION_RECIPE305_SECRET=must-not-leak-in-default"} {
		if !strings.Contains(joined, "\n"+want+"\n") {
			t.Errorf("full launch env missing %q (os.Environ must pass intact)", want)
		}
	}
	def, _ := launchEnvMode(accessmode.Default)
	djoined := "\n" + strings.Join(def, "\n") + "\n"
	if strings.Contains(djoined, "ORION_RECIPE305_SECRET") {
		t.Error("default launch env leaked a secret-shaped var")
	}
	if !strings.Contains(djoined, "\nDISPLAY=:0\n") {
		t.Error("default launch env dropped DISPLAY")
	}
}

func TestLaunchChildStderrExitCapturedBounded(t *testing.T) {
	pid, err := launchStartDetachedMode(accessmode.Default, "/bin/sh",
		[]string{"-c", "echo boom-reason-305 >&2; exit 3"}, nil)
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	deadline := time.Now().Add(3 * time.Second)
	reason := ""
	for time.Now().Before(deadline) {
		reason = launchChildReason(pid)
		if strings.Contains(reason, "boom-reason-305") {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if !strings.Contains(reason, "exit status 3") || !strings.Contains(reason, "boom-reason-305") {
		t.Fatalf("child reason = %q, want exit status 3 + stderr", reason)
	}
	// Bounded: a chatty child cannot grow the capture without limit.
	pid2, err := launchStartDetachedMode(accessmode.Default, "/bin/sh",
		[]string{"-c", "head -c 100000 /dev/zero | tr '\\0' 'x' >&2; echo tail-end-305 >&2; exit 1"}, nil)
	if err != nil {
		t.Fatalf("start2: %v", err)
	}
	deadline = time.Now().Add(3 * time.Second)
	reason = ""
	for time.Now().Before(deadline) {
		reason = launchChildReason(pid2)
		if strings.Contains(reason, "tail-end-305") {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if !strings.Contains(reason, "tail-end-305") {
		t.Fatalf("bounded child reason = %q, want tail kept", reason)
	}
	if len(reason) > launchChildStderrCap+256 {
		t.Fatalf("child reason len %d exceeds bound %d", len(reason), launchChildStderrCap)
	}
}

func TestLaunchShellChildStderrCaptured(t *testing.T) {
	script := launchShellScript("/bin/sh", []string{"-c", "echo shell-boom-305 >&2; exit 2"})
	pid, err := launchStartShellMode(context.Background(), accessmode.Default, script)
	if err != nil {
		t.Fatalf("startShell: %v", err)
	}
	deadline := time.Now().Add(3 * time.Second)
	reason := ""
	for time.Now().Before(deadline) {
		reason = launchChildReason(pid)
		if strings.Contains(reason, "shell-boom-305") {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if !strings.Contains(reason, "shell-boom-305") {
		t.Fatalf("shell child reason = %q, want captured stderr", reason)
	}
}

func TestLaunchURLOneStartedAttemptUnknownWithStderr(t *testing.T) {
	lt := launchTestTool()
	lt.coldStartWait = 300 * time.Millisecond
	lt.lookPath = func(name string) (string, error) {
		switch name {
		case "xdg-open", "gio", "firefox":
			return "/usr/bin/" + name, nil
		}
		return "", errors.New("not found")
	}
	lt.readDir = func(string) ([]os.DirEntry, error) { return nil, os.ErrNotExist }
	lt.readFile = func(string) ([]byte, error) { return nil, os.ErrNotExist }
	starts := 0
	lt.start = func(cmd string, args []string, extraEnv []string) (int, error) {
		starts++
		return 424242, nil
	}
	lt.startShell = func(ctx context.Context, script string) (int, error) {
		starts++
		return 424243, nil
	}
	lt.procScan = func() []launchProc { return nil } // stub exited, no main process
	lt.childReason = func(pid int) string { return "exit status 1; stderr: snap stub died 305" }
	msg := launchExec(t, lt, "https://console.groq.com/login", "url")
	if starts != 1 {
		t.Fatalf("url launch started %d methods, want exactly 1 (no spawn loop)", starts)
	}
	for _, want := range []string{"unverified", "within 300ms", "snap stub died 305", "do NOT claim it opened"} {
		if !strings.Contains(msg, want) {
			t.Errorf("url unknown result %q missing %q", msg, want)
		}
	}
}
