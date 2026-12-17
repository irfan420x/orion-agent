package tools

// launch tool tests (owner order 2026-12-14): desktop-entry
// parsing, the ordered fallback chain, honest failure reporting
// and process verification. No real process is started and no
// real desktop entry is read — every seam is a test double.

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"strings"
	"testing"
)

type fakeDirEntry struct {
	name string
}

func (f fakeDirEntry) Name() string               { return f.name }
func (f fakeDirEntry) IsDir() bool                { return false }
func (f fakeDirEntry) Type() fs.FileMode          { return 0 }
func (f fakeDirEntry) Info() (fs.FileInfo, error) { return nil, errors.New("fake") }

func launchTestTool() *launchTool {
	lt := newLaunchTool()
	// r295: production instances share the package no-relaunch
	// guard; tests get a fresh isolated one so an unknown in one
	// case cannot refuse a same-target launch in another.
	lt.guard = &launchUnknownGuardState{}
	// r305: no 15s cold-start floor in tests unless a case sets
	// it — wait_ms governs, as before.
	lt.coldStartWait = 0
	lt.startShell = func(ctx context.Context, script string) (int, error) {
		return 0, errors.New("shell launch not configured in this test")
	}
	// Hermetic defaults: no real pid/window state leaks into a
	// test that does not set these seams itself.
	lt.pidAlive = func(int) bool { return false }
	lt.runQuery = func(context.Context, string, ...string) (string, error) {
		return "", errors.New("no query in this test")
	}
	lt.windowScan = func() ([]string, bool) { return nil, false }
	// Hermetic session: a display is reachable unless a test
	// overrides this seam (the VM/CI env has none).
	lt.sessionEnv = func() launchSessionState { return launchSessionState{display: true} }
	lt.getenv = func(k string) string {
		switch k {
		case "XDG_DATA_HOME":
			return "/fx/xdg"
		case "XDG_DATA_DIRS":
			return "/fx/sys"
		}
		return ""
	}
	return lt
}

func TestLaunchSplitExec(t *testing.T) {
	cases := []struct {
		in   string
		want []string
	}{
		{`firefox %u`, []string{"firefox"}},
		{`/usr/bin/firefox --new-window %U`, []string{"/usr/bin/firefox", "--new-window"}},
		{`env FOO=1 app %F`, []string{"env", "FOO=1", "app"}},
		{`app "quoted arg" 'single arg'`, []string{"app", "quoted arg", "single arg"}},
		{`app --name=%c %i`, []string{"app", "--name="}},
	}
	for _, c := range cases {
		got := launchSplitExec(c.in)
		if len(got) != len(c.want) {
			t.Fatalf("launchSplitExec(%q) = %q, want %q", c.in, got, c.want)
		}
		for i := range got {
			if got[i] != c.want[i] {
				t.Fatalf("launchSplitExec(%q)[%d] = %q, want %q", c.in, i, got[i], c.want[i])
			}
		}
	}
}

func TestLaunchParseDesktop(t *testing.T) {
	raw := []byte("[Desktop Entry]\nType=Application\nName=Firefox\nExec=/usr/bin/firefox %u\nTerminal=false\n\n[Desktop Action new]\nName=New\nExec=firefox --new-window\n")
	e, ok := parseLaunchDesktop(raw, "firefox")
	if !ok {
		t.Fatal("parseLaunchDesktop returned !ok")
	}
	if e.Name != "Firefox" || len(e.Exec) != 1 || e.Exec[0] != "/usr/bin/firefox" || e.Terminal {
		t.Fatalf("parsed entry = %+v", e)
	}
	if _, ok := parseLaunchDesktop([]byte("[Desktop Entry]\nType=Link\nName=X\nURL=https://x\n"), "x"); ok {
		t.Fatal("a non-Application entry must not parse as launchable")
	}
	if _, ok := parseLaunchDesktop([]byte("Name=NoSection\nExec=foo\n"), "x"); ok {
		t.Fatal("an entry outside [Desktop Entry] must not parse")
	}
}

func TestLaunchAppFallbackErrorNamesEveryTriedMethod(t *testing.T) {
	lt := launchTestTool()
	desktop := []byte("[Desktop Entry]\nType=Application\nName=Firefox\nExec=/usr/bin/firefox %u\n")
	lt.readDir = func(dir string) ([]os.DirEntry, error) {
		if dir == "/fx/xdg/applications" {
			return []os.DirEntry{fakeDirEntry{"firefox.desktop"}}, nil
		}
		return nil, os.ErrNotExist
	}
	lt.readFile = func(path string) ([]byte, error) {
		if path == "/fx/xdg/applications/firefox.desktop" {
			return desktop, nil
		}
		return nil, os.ErrNotExist
	}
	lt.lookPath = func(name string) (string, error) { return "", errors.New("not found: " + name) }
	lt.start = func(cmd string, args []string, extraEnv []string) (int, error) {
		return 0, errors.New("start refused (test)")
	}
	lt.procScan = func() []launchProc { return nil }

	args, _ := json.Marshal(map[string]any{"target": "firefox", "kind": "app", "wait_ms": 1})
	_, err := lt.Execute(context.Background(), args)
	if err == nil {
		t.Fatal("launch of a target whose every start fails must return an error")
	}
	msg := err.Error()
	for _, want := range []string{"desktop entry firefox", "shell nohup", "do not repeat this same call"} {
		if !strings.Contains(msg, want) {
			t.Errorf("error %q missing %q", msg, want)
		}
	}
	// No other method existed: the attempts list must not claim them.
	if strings.Contains(msg, "flatpak run") || strings.Contains(msg, "snap run") || strings.Contains(msg, "gtk-launch") {
		t.Errorf("attempt list names an absent method: %q", msg)
	}
}

func TestLaunchSuccessVerifiesNewProcess(t *testing.T) {
	lt := launchTestTool()
	desktop := []byte("[Desktop Entry]\nType=Application\nName=Firefox\nExec=/usr/bin/firefox %u\n")
	lt.readDir = func(dir string) ([]os.DirEntry, error) {
		if dir == "/fx/xdg/applications" {
			return []os.DirEntry{fakeDirEntry{"firefox.desktop"}}, nil
		}
		return nil, os.ErrNotExist
	}
	lt.readFile = func(path string) ([]byte, error) { return desktop, nil }
	lt.lookPath = func(name string) (string, error) {
		if name == "/usr/bin/firefox" || name == "firefox" {
			return "/usr/bin/firefox", nil
		}
		return "", errors.New("not found")
	}
	calls := 0
	lt.start = func(cmd string, args []string, extraEnv []string) (int, error) { return 999999, nil }
	lt.procScan = func() []launchProc {
		calls++
		if calls == 1 {
			return nil // baseline: nothing running yet
		}
		return []launchProc{{PID: 4242, Cmd: "/usr/bin/firefox --new-window"}}
	}
	args, _ := json.Marshal(map[string]any{"target": "firefox", "kind": "app", "wait_ms": 300})
	msg, err := lt.Execute(context.Background(), args)
	if err != nil {
		t.Fatalf("launch: %v", err)
	}
	for _, want := range []string{"via desktop entry firefox", "pid 999999", "verification: process"} {
		if !strings.Contains(msg, want) {
			t.Errorf("launch output %q missing %q", msg, want)
		}
	}
}

func TestLaunchFallsThroughToNextCandidate(t *testing.T) {
	lt := launchTestTool()
	lt.readDir = func(string) ([]os.DirEntry, error) { return nil, os.ErrNotExist }
	lt.readFile = func(string) ([]byte, error) { return nil, os.ErrNotExist }
	lt.lookPath = func(name string) (string, error) {
		switch name {
		case "xdg-open":
			return "/usr/bin/xdg-open", nil
		case "gio", "google-chrome", "google-chrome-stable", "chromium", "chromium-browser", "firefox":
			return "", errors.New("not found")
		}
		return "", errors.New("not found")
	}
	lt.start = func(cmd string, args []string, extraEnv []string) (int, error) {
		if strings.HasSuffix(cmd, "xdg-open") {
			return 0, errors.New("xdg-open executable missing (test)")
		}
		return 555555, nil
	}
	lt.startShell = func(ctx context.Context, script string) (int, error) { return 555555, nil }
	// Baseline is empty; the browser process appears after the
	// shell fallback starts it (a pre-existing process would be
	// "already running", not verification of this launch).
	scans := 0
	lt.procScan = func() []launchProc {
		scans++
		if scans == 1 {
			return nil
		}
		return []launchProc{{PID: 777, Cmd: "firefox https://example.com/"}}
	}

	args, _ := json.Marshal(map[string]any{"target": "https://example.com/", "kind": "url", "wait_ms": 200})
	msg, err := lt.Execute(context.Background(), args)
	if err != nil {
		t.Fatalf("launch url: %v", err)
	}
	if !strings.Contains(msg, "via shell nohup") || !strings.Contains(msg, "skipped: xdg-open") {
		t.Errorf("launch url output = %q, want the shell nohup fallback + skipped xdg-open", msg)
	}
}

func TestLaunchDetectKind(t *testing.T) {
	lt := launchTestTool()
	lt.lookPath = func(string) (string, error) { return "", errors.New("not found") }
	if k := lt.detectKind("https://example.com/a"); k != "url" {
		t.Errorf("detectKind(url) = %q", k)
	}
	if k := lt.detectKind("file:///etc/hosts"); k != "file" {
		t.Errorf("detectKind(file://) = %q", k)
	}
	if k := lt.detectKind("/etc/hosts"); k != "file" {
		t.Errorf("detectKind(/path) = %q", k)
	}
	if k := lt.detectKind("org.gnome.Calculator"); k != "app" {
		t.Errorf("detectKind(app) = %q", k)
	}
}

func TestLaunchRejectsBadArgs(t *testing.T) {
	lt := launchTestTool()
	for _, raw := range []string{
		`{"target":""}`,
		`{"target":"x","kind":"banana"}`,
		`{"target":"x","wait_ms":99999}`,
		`{"target":"x","args":["a","b","c","d","e","f","g","h","i","j","k","l","m","n","o","p","q"]}`,
	} {
		if _, err := lt.Execute(context.Background(), []byte(raw)); err == nil {
			t.Errorf("launch%s: want invalid_args error, got nil", raw)
		}
	}
}

func TestLaunchHintAlwaysNamesNextStep(t *testing.T) {
	for _, kind := range []string{"app", "file", "url", "binary"} {
		if h := launchHint("x", kind); !strings.Contains(h, "do not call launch again") {
			t.Errorf("hint(%s) = %q, want a do-not-repeat next step", kind, h)
		}
	}
}

func TestInputDesktopHintOnlyOffPlasma(t *testing.T) {
	t.Setenv("XDG_CURRENT_DESKTOP", "ubuntu:GNOME")
	h := inputDesktopHint()
	if !strings.Contains(h, "launch tool") || !strings.Contains(h, "not KDE Plasma") {
		t.Errorf("GNOME hint = %q, want a launch-tool pointer", h)
	}
	t.Setenv("XDG_CURRENT_DESKTOP", "KDE")
	if h := inputDesktopHint(); h != "" {
		t.Errorf("KDE hint = %q, want empty (KWin oracle is available there)", h)
	}
}

func TestLaunchShellScriptChecksCommand(t *testing.T) {
	s := launchShellScript("zzz-missing", []string{"an arg"})
	for _, want := range []string{"command -v", "exit 127", "nohup", "echo $!"} {
		if !strings.Contains(s, want) {
			t.Errorf("shell script %q missing %q", s, want)
		}
	}
}

func TestLaunchUnverifiedSaysDoNotRelaunch(t *testing.T) {
	lt := launchTestTool()
	lt.readDir = func(string) ([]os.DirEntry, error) { return nil, os.ErrNotExist }
	lt.lookPath = func(name string) (string, error) { return "/usr/bin/" + name, nil }
	lt.start = func(cmd string, args []string, extraEnv []string) (int, error) { return 999998, nil }
	// A firefox process was already running before this launch,
	// so the result is unverified (not proof this launch opened
	// anything), not died: with no baseline match, a started pid
	// that exits is the snap-death fall-through instead.
	lt.procScan = func() []launchProc { return []launchProc{{PID: 12345, Cmd: "firefox"}} }
	args, _ := json.Marshal(map[string]any{"target": "firefox", "kind": "app", "wait_ms": 50})
	msg, err := lt.Execute(context.Background(), args)
	if err != nil {
		t.Fatalf("launch: %v", err)
	}
	if !strings.Contains(msg, "unverified") || !strings.Contains(msg, "Do NOT relaunch") || !strings.Contains(msg, "do NOT claim success") {
		t.Fatalf("unverified launch must carry no-relaunch instruction, got: %s", msg)
	}
}
