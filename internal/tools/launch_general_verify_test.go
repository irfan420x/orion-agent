package tools

// General launch verification (round 36): any app/URL/folder/file
// verifies a real process/window or reports unverified. Default
// handler resolution gives folders/URLs real expect tokens —
// previously file candidates had none and delegates self-verified.

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"
)

type fakeDirInfo struct{ fakeFileInfo }

func (fakeDirInfo) IsDir() bool { return true }

func handlerDesktop(lt *launchTool, dir, id, body string) {
	lt.readFile = func(p string) ([]byte, error) {
		if p == dir+"/"+id+".desktop" {
			return []byte(body), nil
		}
		return nil, os.ErrNotExist
	}
}

func queryReturns(want, out string) func(context.Context, string, ...string) (string, error) {
	return func(_ context.Context, name string, _ ...string) (string, error) {
		if name == want {
			return out, nil
		}
		return "", errors.New("no query: " + name)
	}
}

func launchExec(t *testing.T, lt *launchTool, target, kind string) string {
	t.Helper()
	args, _ := json.Marshal(map[string]any{"target": target, "kind": kind, "wait_ms": 250})
	msg, err := lt.Execute(context.Background(), args)
	if err != nil {
		t.Fatalf("launch %s %s: %v", kind, target, err)
	}
	return msg
}

func wantContains(t *testing.T, msg string, wants ...string) {
	t.Helper()
	for _, w := range wants {
		if !strings.Contains(msg, w) {
			t.Errorf("output %q missing %q", msg, w)
		}
	}
}

func appears(pid int, cmd string) func() []launchProc {
	scans := 0
	return func() []launchProc {
		scans++
		if scans == 1 {
			return nil
		}
		return []launchProc{{PID: pid, Cmd: cmd}}
	}
}

func folderTool() *launchTool {
	lt := launchTestTool()
	handlerDesktop(lt, "/fx/xdg/applications", "org.gnome.Nautilus",
		"[Desktop Entry]\nType=Application\nName=Files\nExec=/usr/bin/nautilus --new-window %U\n")
	lt.stat = func(string) (os.FileInfo, error) { return fakeDirInfo{}, nil }
	lt.runQuery = queryReturns("xdg-mime", "org.gnome.Nautilus.desktop\n")
	lt.lookPath = func(name string) (string, error) { return "/usr/bin/" + name, nil }
	lt.pidAlive = func(int) bool { return false }
	return lt
}

func TestLaunchFolderVerifiesViaDefaultHandler(t *testing.T) {
	lt := folderTool()
	var gotCmd string
	var gotArgs []string
	lt.start = func(cmd string, args []string, _ []string) (int, error) {
		gotCmd, gotArgs = cmd, append([]string{}, args...)
		return 61001, nil
	}
	lt.procScan = appears(61002, "/usr/bin/nautilus --new-window /home/owner/Downloads")
	msg := launchExec(t, lt, "/home/owner/Downloads", "file")
	if gotCmd != "/usr/bin/nautilus" || strings.Join(gotArgs, " ") != "--new-window /home/owner/Downloads" {
		t.Fatalf("started %q %q, want nautilus handler with the folder", gotCmd, gotArgs)
	}
	wantContains(t, msg, "launched", "default handler org.gnome.Nautilus", "verification: process", "nautilus")
}

func TestLaunchURLSnapDefaultBrowserScopedAndVerified(t *testing.T) {
	lt := launchTestTool()
	handlerDesktop(lt, "/var/lib/snapd/desktop/applications", "firefox_firefox",
		"[Desktop Entry]\nType=Application\nName=Firefox\nExec=env BAMF_DESKTOP_FILE_HINT=/var/lib/snapd/desktop/applications/firefox_firefox.desktop /snap/bin/firefox %u\n")
	lt.runQuery = queryReturns("xdg-settings", "firefox_firefox.desktop\n")
	lt.lookPath = func(name string) (string, error) { return "/usr/bin/" + name, nil }
	var gotCmd string
	var gotArgs []string
	lt.start = func(cmd string, args []string, _ []string) (int, error) {
		gotCmd, gotArgs = cmd, append([]string{}, args...)
		return 62001, nil
	}
	lt.pidAlive = func(int) bool { return false }
	lt.procScan = appears(62002, "/snap/firefox/1234/usr/lib/firefox/firefox https://example.com/")
	msg := launchExec(t, lt, "https://example.com/", "url")
	if gotCmd != "/usr/bin/systemd-run" || !strings.Contains(strings.Join(gotArgs, " "), "/snap/bin/firefox https://example.com/") {
		t.Fatalf("started %q %q, want snap firefox + URL via systemd-run", gotCmd, gotArgs)
	}
	wantContains(t, msg, "launched", "default handler firefox_firefox", "systemd-run --user --scope", "verification: process")
}

func TestLaunchFolderDeadHandlerFallsThroughToXdgOpen(t *testing.T) {
	lt := folderTool()
	opened := false
	lt.start = func(cmd string, _ []string, _ []string) (int, error) {
		opened = opened || strings.HasSuffix(cmd, "xdg-open")
		return 63001, nil
	}
	lt.procScan = func() []launchProc {
		if !opened {
			return nil
		}
		return []launchProc{{PID: 63002, Cmd: "/usr/bin/nautilus /home/owner/Downloads"}}
	}
	msg := launchExec(t, lt, "/home/owner/Downloads", "file")
	wantContains(t, msg, "launched", "via xdg-open", "verification: process", "skipped: default handler")
}

func TestLaunchFolderAlreadyRunningHonestUnverifiedNoDouble(t *testing.T) {
	lt := folderTool()
	starts := 0
	lt.start = func(string, []string, []string) (int, error) { starts++; return 64001, nil }
	lt.procScan = func() []launchProc { return []launchProc{{PID: 64002, Cmd: "/usr/bin/nautilus /home/owner"}} }
	msg := launchExec(t, lt, "/home/owner/Downloads", "file")
	if starts != 1 {
		t.Fatalf("started %d candidates, want exactly 1 (no double launch)", starts)
	}
	wantContains(t, msg, "started", "default handler org.gnome.Nautilus", "verification: unverified", "do NOT claim it opened")
}

func TestLaunchURLDelegatePidAloneIsNotVerification(t *testing.T) {
	lt := launchTestTool()
	lt.lookPath = func(name string) (string, error) {
		if name == "xdg-open" {
			return "/usr/bin/xdg-open", nil
		}
		return "", errors.New("not found: " + name)
	}
	lt.start = func(string, []string, []string) (int, error) { return 65001, nil }
	lt.pidAlive = func(int) bool { return true } // hung delegate, no browser ever
	lt.procScan = func() []launchProc { return nil }
	args, _ := json.Marshal(map[string]any{"target": "https://example.com/", "kind": "url", "wait_ms": 250})
	msg, err := lt.Execute(context.Background(), args)
	if err != nil {
		t.Fatalf("r305 one-attempt unknown is a result, not an error: %v", err)
	}
	// Core intent unchanged: a sustained delegate pid alone is
	// never verification / never "launched".
	wantContains(t, msg, "xdg-open", "verification: unverified", "do NOT claim it opened")
	if strings.Contains(msg, "launched") {
		t.Fatalf("delegate pid alone reported as launched: %q", msg)
	}
}

func TestLaunchURLWindowBindsByHostWhenBrowserAlreadyRunning(t *testing.T) {
	lt := launchTestTool()
	handlerDesktop(lt, "/fx/xdg/applications", "google-chrome",
		"[Desktop Entry]\nType=Application\nName=Google Chrome\nExec=/usr/bin/google-chrome-stable %U\n")
	lt.runQuery = queryReturns("xdg-settings", "google-chrome.desktop\n")
	lt.lookPath = func(name string) (string, error) { return "/usr/bin/" + name, nil }
	started := false
	lt.start = func(string, []string, []string) (int, error) { started = true; return 66001, nil }
	lt.pidAlive = func(int) bool { return false }
	lt.procScan = func() []launchProc { return []launchProc{{PID: 66002, Cmd: "/opt/google/chrome/chrome"}} }
	lt.windowScan = func() ([]string, bool) {
		if !started {
			return []string{"New Tab"}, true
		}
		return []string{"New Tab", "Example Domain - Google Chrome"}, true
	}
	msg := launchExec(t, lt, "https://example.com/", "url")
	wantContains(t, msg, "launched", `window: verified "Example Domain - Google Chrome"`)
}
