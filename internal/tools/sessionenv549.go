package tools

// r549 Lane A shot549 session-env leg (Atlas 0dbd62b9 live fail):
// the systemd daemon env lacks DISPLAY/WAYLAND_DISPLAY/
// XDG_CURRENT_DESKTOP, so screenshotTool.sessionKind()=="" refused
// capture before the portal backend was even tried — although the
// portal needs only the session bus (Atlas: portal helper works).
// Worse, a bare WAYLAND_DISPLAY without desktop identity
// classifies as sessionPlasma (screenshotSessionClass) and the
// sensitive union fails closed on the KWin error, so discovery
// must recover desktop identity too, not just display vars.
//
// Discovery: `systemctl --user show-environment` reads the systemd
// user manager environment, which the graphical session imports
// (DISPLAY, WAYLAND_DISPLAY, XDG_CURRENT_DESKTOP, ...). Whitelist
// keys only, fill-unset-only (daemon env always wins), bounded
// exec, cached briefly. The overlay feeds session/desktop
// classification; childEnv549 injects missing vars into capture/
// helper child env at the only two exec seams in screenshot/ground
// (defaultExecCmd, runHelperProcess). No process-env mutation.

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/irfan/orion/internal/launchargs"
)

// sessionEnvKeys549 is the exact whitelist discovery may recover:
// graphical-session identity only, never credentials.
var sessionEnvKeys549 = map[string]bool{
	"DISPLAY":                  true,
	"WAYLAND_DISPLAY":          true,
	"XDG_CURRENT_DESKTOP":      true,
	"XDG_SESSION_DESKTOP":      true,
	"DBUS_SESSION_BUS_ADDRESS": true,
}

const (
	sessionEnv549Timeout  = 3 * time.Second
	sessionEnv549CacheTTL = 30 * time.Second
	sessionEnv549MaxOut   = 64 * 1024
	sessionEnv549MaxValue = 512
)

// systemctlSystemPaths1253 are the standard system locations
// probed when the daemon PATH cannot resolve systemctl
// (ctlpath1253). Var = test seam; the daemon never reassigns.
var systemctlSystemPaths1253 = []string{"/usr/bin/systemctl", "/bin/systemctl"}

// sessionEnvProbe549 is the discovery exec seam (tests stub it).
// It returns raw `systemctl --user show-environment` output.
var sessionEnvProbe549 = func(ctx context.Context) (string, error) {
	ctl, err := resolveSystemctlPath1253()
	if err != nil {
		return "", err
	}
	cctx, cancel := context.WithTimeout(ctx, sessionEnv549Timeout)
	defer cancel()
	cmd := exec.CommandContext(cctx, ctl, "--user", "show-environment")
	// Scrubbed env: systemctl needs XDG_RUNTIME_DIR (survives
	// scrub) to reach the user manager, never daemon credentials.
	cmd.Env = scrubEnv()
	launchargs.Group(cmd)
	cmd.Cancel = func() error {
		if cmd.Process != nil {
			return launchargs.Signal(-cmd.Process.Pid, syscall.SIGKILL)
		}
		return nil
	}
	cmd.WaitDelay = 2 * time.Second
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &cappedWriter{buf: &stdout, limit: sessionEnv549MaxOut}
	cmd.Stderr = &cappedWriter{buf: &stderr, limit: 4096}
	if err := cmd.Run(); err != nil {
		return "", err
	}
	return stdout.String(), nil
}

// resolveSystemctlPath1253 resolves systemctl on the daemon
// PATH; on failure or a non-absolute result (relative entry,
// ErrDot shape) it falls back to the standard system locations,
// executable regular file only, so a cwd-planted systemctl can
// never shadow the system one (ctlpath1253, prlimitpath1252
// shape). Failure stays an honest error: discovery fail-closed.
func resolveSystemctlPath1253() (string, error) {
	p, err := exec.LookPath("systemctl")
	if err == nil && filepath.IsAbs(p) {
		return p, nil
	}
	for _, cand := range systemctlSystemPaths1253 {
		if fi, serr := os.Stat(cand); serr == nil && fi.Mode().IsRegular() && fi.Mode()&0o111 != 0 {
			return cand, nil
		}
	}
	if err != nil {
		return "", err
	}
	return "", exec.ErrNotFound
}

var (
	sessionEnv549Mu     sync.Mutex
	sessionEnv549Cached map[string]string
	sessionEnv549At     time.Time
)

// parseShowEnvironment549 parses KEY=VALUE lines, keeping only
// whitelisted keys with sane values. Malformed lines are skipped,
// never guessed.
func parseShowEnvironment549(out string) map[string]string {
	vals := map[string]string{}
	for _, line := range strings.Split(out, "\n") {
		key, value, ok := strings.Cut(strings.TrimSpace(line), "=")
		if !ok || !sessionEnvKeys549[key] {
			continue
		}
		if value == "" || len(value) > sessionEnv549MaxValue ||
			strings.ContainsAny(value, "\n\r\x00") {
			continue
		}
		vals[key] = value
	}
	return vals
}

// ensureSessionEnv549 discovers session vars when the daemon env
// (via base) has NO graphical session at all — both display vars
// unset, the systemd-daemon shape from the live fail. A session
// that is already classified (either display var set) is never
// second-guessed: discovery must not reclassify a working X11/
// Wayland session or a hermetic test desktop. Residual: WAYLAND
// set with desktop identity missing still classifies Plasma and
// fails closed as before. A failed probe leaves the cache empty:
// classification then behaves exactly as before (honest
// no-session refusal), never faked.
func ensureSessionEnv549(ctx context.Context, base func(string) string) {
	if base("DISPLAY") != "" || base("WAYLAND_DISPLAY") != "" {
		return
	}
	sessionEnv549Mu.Lock()
	fresh := sessionEnv549Cached != nil &&
		time.Since(sessionEnv549At) < sessionEnv549CacheTTL
	sessionEnv549Mu.Unlock()
	if fresh {
		return
	}
	out, err := sessionEnvProbe549(ctx)
	vals := map[string]string{}
	if err == nil {
		vals = parseShowEnvironment549(out)
	}
	sessionEnv549Mu.Lock()
	sessionEnv549Cached = vals
	sessionEnv549At = time.Now()
	sessionEnv549Mu.Unlock()
}

// sessionGetenv549 overlays discovered vars under base: base
// (daemon env) always wins, discovery only fills unset keys.
func sessionGetenv549(base func(string) string) func(string) string {
	return func(key string) string {
		if v := base(key); v != "" {
			return v
		}
		if !sessionEnvKeys549[key] {
			return ""
		}
		sessionEnv549Mu.Lock()
		defer sessionEnv549Mu.Unlock()
		return sessionEnv549Cached[key]
	}
}

// childEnv549 appends discovered session vars missing from env,
// so capture backends and helpers inherit the graphical session
// the daemon env lacked. Priority (F36): an explicit child entry
// wins — present even when empty, it is a decision, not an
// absence — and discovery fills only keys absent from env. The
// parent process env is never consulted: env is the child's
// explicit exec environment, so a key present in the parent but
// absent here reaches the child only through this fill, and
// gating the fill on os.Getenv made the result depend on
// whether the daemon (or test runner) itself sat inside a
// desktop session, silently dropping the var on exactly those
// hosts.
func childEnv549(env []string) []string {
	sessionEnv549Mu.Lock()
	cached := sessionEnv549Cached
	sessionEnv549Mu.Unlock()
	if len(cached) == 0 {
		return env
	}
	present := map[string]bool{}
	for _, kv := range env {
		key, _, _ := strings.Cut(kv, "=")
		present[key] = true
	}
	out := env
	for key, value := range cached {
		if !present[key] {
			out = append(out, key+"="+value)
		}
	}
	return out
}

// resetSessionEnv549ForTest clears the discovery cache.
func resetSessionEnv549ForTest() {
	sessionEnv549Mu.Lock()
	sessionEnv549Cached = nil
	sessionEnv549At = time.Time{}
	sessionEnv549Mu.Unlock()
}
