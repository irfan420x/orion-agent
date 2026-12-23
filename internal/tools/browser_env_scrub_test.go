package tools

// Browser env scrub (audit P1-3 + P2-5): the headless Chromium
// child must go through the same scrubEnv choke-point as
// shell_exec/code_exec/TTS — before this fix browserChildEnv
// passed the daemon's whole environment minus DISPLAY /
// WAYLAND_DISPLAY, so every secret-named, secret-shaped,
// URL-credential and high-entropy variable in the daemon's env
// reached a process rendering untrusted web content. The local
// desktop helpers (ground/input/screenshot/misc) had the same
// hole in the other direction: no Env at all, i.e. the full
// daemon environment inherited verbatim.

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// envScrubSecrets sets one variable per leak class. The values
// are fake; the names/shapes are the point.
func envScrubSecrets(t *testing.T) {
	t.Helper()
	// Secret-named.
	t.Setenv("OPENAI_API_KEY", "fake-secret-named-value")
	t.Setenv("ORION_TELEGRAM_TOKEN", "fake-orion-token-value")
	t.Setenv("MY_PRIVATE_KEY", "fake-private-key-value")
	// Secret-shaped value under an innocuous name.
	t.Setenv("INNOCUOUS_NOTE", "sk-ant-fakehighentropyvalue0123456789")
	// Generic high-entropy single token under an innocuous name
	// (64 hex chars, near-uniform distribution).
	t.Setenv("RANDOM_BLOB", "9f2c41a8b7e03d5f6a1c94e827b0d3f5a6c18e2b4970d5f3a8c1e6b2947d0f5a3")
	// URL userinfo carrying a password, non-proxy name.
	t.Setenv("SERVICE_URL", "https://svc-user:fake-url-pass@service.example/path")
	// Credential-bearing proxy URL.
	t.Setenv("HTTPS_PROXY", "http://proxy-user:fake-proxy-pass@proxy.example:8080")
}

// Match environment keys only at the start of an entry. A legitimate
// credential-less BUNDLE_HTTPS_PROXY must not be mistaken for HTTPS_PROXY.
// Credential values are still checked everywhere in the output.
func envContainsLeak(joined, leak string) bool {
	if !strings.HasSuffix(leak, "=") {
		return strings.Contains(joined, leak)
	}
	for _, entry := range strings.Split(joined, "\n") {
		if strings.HasPrefix(entry, leak) {
			return true
		}
	}
	return false
}

var envScrubLeaks = []string{
	"fake-secret-named-value",
	"fake-orion-token-value",
	"fake-private-key-value",
	"sk-ant-fakehighentropyvalue0123456789",
	"9f2c41a8b7e03d5f6a1c94e827b0d3f5a6c18e2b4970d5f3a8c1e6b2947d0f5a3",
	"fake-url-pass",
	"fake-proxy-pass",
	"OPENAI_API_KEY=",
	"SERVICE_URL=",
	"HTTPS_PROXY=",
}

// TestBrowserChildEnvScrubsSecrets: no leak class reaches the
// Chromium child, DISPLAY/WAYLAND_DISPLAY stay stripped
// (headless guarantee), and the variables Chromium legitimately
// needs survive.
func TestBrowserChildEnvScrubsSecrets(t *testing.T) {
	envScrubSecrets(t)
	t.Setenv("DISPLAY", ":99")
	t.Setenv("WAYLAND_DISPLAY", "wayland-99")
	// Needed by Chromium / its helpers.
	t.Setenv("HOME", "/home/fakeuser")
	t.Setenv("PATH", "/usr/local/bin:/usr/bin:/bin")
	t.Setenv("TMPDIR", "/tmp/fake-tmp")
	t.Setenv("LANG", "en_US.UTF-8")
	t.Setenv("LC_ALL", "en_US.UTF-8")
	t.Setenv("TZ", "Asia/Singapore")
	t.Setenv("USER", "fakeuser")
	t.Setenv("XDG_CACHE_HOME", "/home/fakeuser/.cache")
	t.Setenv("XDG_RUNTIME_DIR", "/run/user/1000")
	t.Setenv("SSL_CERT_FILE", "/etc/ssl/certs/ca-certificates.crt")
	t.Setenv("FONTCONFIG_PATH", "/etc/fonts")
	// Credential-less proxy settings keep working.
	t.Setenv("http_proxy", "http://proxy.example:8080")
	t.Setenv("NO_PROXY", "localhost,127.0.0.1")

	joined := strings.Join(browserChildEnv(), "\n")
	for _, leak := range envScrubLeaks {
		if envContainsLeak(joined, leak) {
			t.Errorf("browserChildEnv leaked %q", leak)
		}
	}
	for _, gone := range []string{"DISPLAY=", "WAYLAND_DISPLAY="} {
		if envContainsLeak(joined, gone) {
			t.Errorf("browserChildEnv kept %q; headless guarantee broken", gone)
		}
	}
	for _, keep := range []string{
		"HOME=/home/fakeuser",
		"PATH=/home/fakeuser/.local/bin:/usr/local/bin:/usr/bin:/bin", // browserpath1230
		"TMPDIR=/tmp/fake-tmp",
		"LANG=en_US.UTF-8",
		"LC_ALL=en_US.UTF-8",
		"TZ=Asia/Singapore",
		"USER=fakeuser",
		"XDG_CACHE_HOME=/home/fakeuser/.cache",
		"XDG_RUNTIME_DIR=/run/user/1000",
		"SSL_CERT_FILE=/etc/ssl/certs/ca-certificates.crt",
		"FONTCONFIG_PATH=/etc/fonts",
		"http_proxy=http://proxy.example:8080",
		"NO_PROXY=localhost,127.0.0.1",
	} {
		if !strings.Contains(joined, keep) {
			t.Errorf("browserChildEnv dropped needed %q", keep)
		}
	}
}

// TestHelperExecSitesScrubEnv: the local desktop helpers
// (ground's runHelperProcess, screenshot's defaultExecCmd,
// input's ydotool + KWin helper) run with the scrubbed env —
// secrets gone — while the desktop-session variables they
// legitimately need (DISPLAY, WAYLAND_DISPLAY,
// XDG_RUNTIME_DIR, DBUS_SESSION_BUS_ADDRESS, YDOTOOL_SOCKET)
// survive, unlike the browser child where display vars are
// stripped on purpose.
func TestHelperExecSitesScrubEnv(t *testing.T) {
	envScrubSecrets(t)
	t.Setenv("DISPLAY", ":99")
	t.Setenv("WAYLAND_DISPLAY", "wayland-99")
	t.Setenv("XDG_RUNTIME_DIR", "/run/user/1000")
	t.Setenv("DBUS_SESSION_BUS_ADDRESS", "unix:path=/run/user/1000/bus,guid=0123456789abcdef0123456789abcdef")
	t.Setenv("YDOTOOL_SOCKET", "/run/user/1000/.ydotool_socket")
	t.Setenv("HOME", "/home/fakeuser")
	t.Setenv("PATH", "/usr/local/bin:/usr/bin:/bin")

	// The generic high-entropy blob is a browser-only extra leg;
	// the shared choke-point contract asserted here is the
	// secret-named / secret-shaped / URL-credential classes.
	helperLeaks := []string{
		"fake-secret-named-value",
		"fake-orion-token-value",
		"fake-private-key-value",
		"sk-ant-fakehighentropyvalue0123456789",
		"fake-url-pass",
		"fake-proxy-pass",
	}
	keeps := []string{
		"DISPLAY=:99",
		"WAYLAND_DISPLAY=wayland-99",
		"XDG_RUNTIME_DIR=/run/user/1000",
		"DBUS_SESSION_BUS_ADDRESS=unix:path=/run/user/1000/bus",
		"YDOTOOL_SOCKET=/run/user/1000/.ydotool_socket",
		"HOME=/home/fakeuser",
	}
	check := func(name, out string) {
		t.Helper()
		for _, leak := range helperLeaks {
			if strings.Contains(out, leak) {
				t.Errorf("%s leaked %q to helper child", name, leak)
			}
		}
		for _, keep := range keeps {
			if !strings.Contains(out, keep) {
				t.Errorf("%s dropped needed %q", name, keep)
			}
		}
	}

	ctx := context.Background()

	out, err := runHelperProcess(ctx, "/bin/sh", []string{"-c", "env"}, 10*time.Second)
	if err != nil {
		t.Fatalf("runHelperProcess: %v", err)
	}
	check("runHelperProcess", string(out))

	sout, err := defaultExecCmd(ctx, "/bin/sh", "-c", "env")
	if err != nil {
		t.Fatalf("defaultExecCmd: %v", err)
	}
	check("defaultExecCmd", sout)

	tool := &inputTool{lookPath: func(string) (string, error) { return "/bin/sh", nil }}
	yout, err := tool.defaultYdotool(ctx, "", "-c", "env")
	if err != nil {
		t.Fatalf("defaultYdotool: %v", err)
	}
	check("defaultYdotool", yout)

	helper := filepath.Join(t.TempDir(), "envhelper.py")
	if err := os.WriteFile(helper, []byte("import os,sys\nsys.stdout.write('\\n'.join(k+'='+v for k,v in os.environ.items()))\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	kout, err := tool.defaultRunKWinHelper(ctx, helper)
	if err != nil {
		t.Fatalf("defaultRunKWinHelper: %v", err)
	}
	check("defaultRunKWinHelper", string(kout))
}

// TestLaunchExecSitesScrubEnv: the launch tool's three exec sites
// (launchStartDetached, launchStartShell, launchRunQuery) run with
// the scrubbed env. Before this fix they inherited the daemon's
// whole environment (detached set Env only when extraEnv was
// non-empty, and then from os.Environ()), so the browser tool's
// auto fallback — launchTarget with a URL, starting
// chrome/firefox/xdg-open — handed every daemon credential to a
// real browser rendering untrusted content: audit P1-3 reopened
// through the launch path. Desktop-session variables a GUI app
// legitimately needs (DISPLAY, WAYLAND_DISPLAY,
// XDG_RUNTIME_DIR, DBUS_SESSION_BUS_ADDRESS, XAUTHORITY) survive;
// SSH_AUTH_SOCK does not (see scrubEnv: agent access is a signing
// oracle, dropped by secure default). extraEnv is appended after
// the scrubbed base, so an explicit internal override wins.
func TestLaunchExecSitesScrubEnv(t *testing.T) {
	envScrubSecrets(t)
	t.Setenv("DISPLAY", ":99")
	t.Setenv("WAYLAND_DISPLAY", "wayland-99")
	t.Setenv("XDG_RUNTIME_DIR", "/run/user/1000")
	t.Setenv("DBUS_SESSION_BUS_ADDRESS", "unix:path=/run/user/1000/bus,guid=0123456789abcdef0123456789abcdef")
	t.Setenv("XAUTHORITY", "/run/user/1000/xauth_fake")
	t.Setenv("SSH_AUTH_SOCK", "/run/user/1000/ssh-agent.socket")
	t.Setenv("HOME", "/home/fakeuser")
	t.Setenv("PATH", "/usr/local/bin:/usr/bin:/bin")

	leaks := []string{
		"fake-secret-named-value",
		"fake-orion-token-value",
		"fake-private-key-value",
		"sk-ant-fakehighentropyvalue0123456789",
		"fake-url-pass",
		"fake-proxy-pass",
		"SSH_AUTH_SOCK=",
	}
	keeps := []string{
		"DISPLAY=:99",
		"WAYLAND_DISPLAY=wayland-99",
		"XDG_RUNTIME_DIR=/run/user/1000",
		"DBUS_SESSION_BUS_ADDRESS=unix:path=/run/user/1000/bus",
		"XAUTHORITY=/run/user/1000/xauth_fake",
		"HOME=/home/fakeuser",
	}
	check := func(name, out string) {
		t.Helper()
		for _, leak := range leaks {
			if strings.Contains(out, leak) {
				t.Errorf("%s leaked %q to launched child", name, leak)
			}
		}
		for _, keep := range keeps {
			if !strings.Contains(out, keep) {
				t.Errorf("%s dropped needed %q", name, keep)
			}
		}
	}

	ctx := context.Background()

	qout, err := launchRunQuery(ctx, "sh", "-c", "env")
	if err != nil {
		t.Fatalf("launchRunQuery: %v", err)
	}
	check("launchRunQuery", qout)

	shellFile := filepath.Join(t.TempDir(), "shell-env.txt")
	if _, err := launchStartShell(ctx, "env > "+launchShellQuote(shellFile)+"; echo 4242"); err != nil {
		t.Fatalf("launchStartShell: %v", err)
	}
	raw, err := os.ReadFile(shellFile)
	if err != nil {
		t.Fatalf("read launchStartShell env file: %v", err)
	}
	check("launchStartShell", string(raw))

	// Detached with no extraEnv was the worst case: Env stayed
	// nil, i.e. the full daemon environment inherited verbatim.
	readDetachedEnv := func(name string, extraEnv []string) string {
		t.Helper()
		f := filepath.Join(t.TempDir(), name)
		if _, err := launchStartDetached("/bin/sh", []string{"-c", "env > " + launchShellQuote(f)}, extraEnv); err != nil {
			t.Fatalf("launchStartDetached(%s): %v", name, err)
		}
		deadline := time.Now().Add(10 * time.Second)
		for {
			raw, err := os.ReadFile(f)
			if err == nil && strings.Contains(string(raw), "HOME=/home/fakeuser") {
				return string(raw)
			}
			if time.Now().After(deadline) {
				t.Fatalf("launchStartDetached(%s): env file never completed (err=%v, got %q)", name, err, raw)
			}
			time.Sleep(20 * time.Millisecond)
		}
	}
	check("launchStartDetached(nil extraEnv)", readDetachedEnv("detached-env.txt", nil))

	// extraEnv rides after the scrubbed base: present, and an
	// override of a scrubbed-base variable wins.
	extra := readDetachedEnv("detached-extra-env.txt", []string{"LAUNCH_EXTRA=fake-extra", "DISPLAY=:77"})
	for _, leak := range leaks {
		if strings.Contains(extra, leak) {
			t.Errorf("launchStartDetached(extraEnv) leaked %q to launched child", leak)
		}
	}
	if !strings.Contains(extra, "LAUNCH_EXTRA=fake-extra") {
		t.Errorf("launchStartDetached(extraEnv) dropped extraEnv")
	}
	if !strings.Contains(extra, "DISPLAY=:77") || strings.Contains(extra, "DISPLAY=:99") {
		t.Errorf("launchStartDetached(extraEnv) DISPLAY override did not win: %q", extra)
	}
	if !strings.Contains(extra, "XAUTHORITY=/run/user/1000/xauth_fake") {
		t.Errorf("launchStartDetached(extraEnv) dropped XAUTHORITY")
	}
}

// TestScrubEnvBearerBasicAndAuthPaths: a Bearer/Basic credential
// under an innocuous name is a secret by shape and drops (the
// scanner's bearerRe/basicRe shapes, which secretValuePatterns
// was missing); ordinary prose after "Basic" survives. XAUTHORITY
// is the one narrow exception to the AUTH name rule — it is a
// path to the X cookie file, not a credential, and GUI children
// need it when it is non-default — but the exception is name-leg
// only: a secret-shaped value under that name still drops.
// SSH_AUTH_SOCK gets no exception: the socket path is not itself
// a credential, but it is live access to the ssh-agent signing
// oracle for every loaded key, and no launched GUI app (least of
// all a browser) needs it — secure default is drop.
func TestScrubEnvBearerBasicAndAuthPaths(t *testing.T) {
	t.Setenv("HEADER_NOTE", "Authorization: Bearer fakebearer0123456789")
	t.Setenv("BASIC_NOTE", "Basic dXNlcjpwYXNzd29yZA==")
	t.Setenv("PROSE_NOTE", "Basic training starts on Monday")
	t.Setenv("XAUTHORITY", "/run/user/1000/xauth_fake")
	t.Setenv("SSH_AUTH_SOCK", "/run/user/1000/ssh-agent.socket")
	t.Setenv("GPG_AGENT_INFO", "/run/user/1000/gnupg/S.gpg-agent:1234:1")
	t.Setenv("PATH", "/usr/bin:/bin")

	joined := strings.Join(scrubEnv(), "\n")
	for _, leak := range []string{"fakebearer0123456789", "dXNlcjpwYXNzd29yZA==", "SSH_AUTH_SOCK=", "GPG_AGENT_INFO="} {
		if envContainsLeak(joined, leak) {
			t.Errorf("scrubEnv leaked %q", leak)
		}
	}
	for _, keep := range []string{
		"PROSE_NOTE=Basic training starts on Monday",
		"XAUTHORITY=/run/user/1000/xauth_fake",
		"PATH=/usr/bin:/bin",
	} {
		if !strings.Contains(joined, keep) {
			t.Errorf("scrubEnv dropped needed %q", keep)
		}
	}

	t.Setenv("XAUTHORITY", "sk-ant-fakehighentropyvalue0123456789")
	if joined := strings.Join(scrubEnv(), "\n"); strings.Contains(joined, "sk-ant-fakehighentropyvalue0123456789") {
		t.Errorf("scrubEnv XAUTHORITY exception bypassed the value-shape leg")
	}
}
