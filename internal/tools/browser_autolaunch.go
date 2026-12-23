package tools

// Browser auto-launch (r209 slice A, Atlas 08:47 exact spec):
// a BiDi dial refusal used to be a dead end ("start Firefox
// with --remote-debugging-port 9222" and nothing else). Now, in
// FULL access only, Orion launches the real Firefox itself with
// --remote-debugging-port <port> on the same (default) profile,
// waits for the loopback port, and retries the connect exactly
// once. Boundaries:
//   - default/non-full access NEVER launches: honest refusal
//     naming full access as the requirement;
//   - only connection-refused (nothing listening) triggers
//     this: a handshake/protocol/session failure means
//     something IS on the port, and launching over it would be
//     wrong — the original error stands;
//   - Firefox already running without the port: a second
//     Firefox on the same profile would just hand off to the
//     running one and never open the port, so no launch is
//     attempted. The message says so plainly; navigate hands
//     the URL to the launch-chain fallback and reports its
//     verification verbatim (no session-control claim),
//     snapshot/click get the honest error only;
//   - the launched Firefox is the operator's browser on their
//     profile (no -P/-profile, no throwaway profile): it is
//     left running afterwards, never closed or killed here.

import (
	"context"
	"errors"
	"fmt"
	"net"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/irfan/orion/internal/accessmode"
	"github.com/irfan/orion/internal/browserargs"
)

// browserFirefoxWaitTimeout bounds waiting for the auto-launched
// Firefox to open its BiDi port. A var so tests can shrink it.
// The whole session action stays bounded by
// browserSessionTimeout above this.
var browserFirefoxWaitTimeout = 15 * time.Second

// firefoxLaunchArgs is the exact argv tail for the auto-launch:
// the debugging port and nothing else. No -P/-profile means the
// operator's default profile — the logged-in session the tool
// exists to drive.
func firefoxLaunchArgs(port int) []string {
	return []string{"--remote-debugging-port", strconv.Itoa(port)}
}

// launchFirefoxReal starts the real Firefox detached (own
// session — launchStartDetachedMode), so it survives the daemon
// turn and shows on the operator's desktop like a manual start.
// Full access only (gate in ensureFirefoxSession), so it gets
// the intact desktop session env (r305 recipe).
func launchFirefoxReal(ctx context.Context, port int) error {
	// hookffpath1231: resolve against the scrubbed +
	// ~/.local/bin-augmented PATH (path1216/browserpath1230
	// shape), not the daemon PATH — a firefox installed only
	// in ~/.local/bin was "not found" although shell_exec
	// finds the same bare name. The child env is
	// launchStartDetachedMode's full-access desktop recipe,
	// ~/.local/bin on its PATH too since launchpath1232.
	env := shellEnv1216(scrubEnv())
	bin := ""
	for _, cand := range []string{"firefox", "firefox-esr"} {
		if p, err := lookPathInEnv1227(cand, env); err == nil {
			bin = p
			break
		}
	}
	if bin == "" {
		return fmt.Errorf("no firefox or firefox-esr binary in PATH")
	}
	_, err := launchStartDetachedMode(accessmode.Full, bin, firefoxLaunchArgs(port), nil)
	return err
}

// firefoxRunningReal reports whether a Firefox process exists
// (any profile): /proc cmdline scan, the launch tool's seam.
func firefoxRunningReal() bool {
	return firefoxRunningFromProcs(launchScanProcs())
}

// firefoxRunningFromProcs matches on the executable basename of
// argv[0] only, so `grep firefox` or a path merely mentioning
// firefox never counts as a running browser.
func firefoxRunningFromProcs(procs []launchProc) bool {
	for _, p := range procs {
		fields := strings.Fields(p.Cmd)
		if len(fields) == 0 {
			continue
		}
		switch filepath.Base(fields[0]) {
		case "firefox", "firefox-esr", "firefox-bin":
			return true
		}
	}
	return false
}

// waitBiDiPort polls the loopback port until something accepts
// or the wait budget / context runs out. Condition polling, no
// fixed sleep-and-hope.
func waitBiDiPort(ctx context.Context, port int) error {
	deadline := time.Now().Add(browserFirefoxWaitTimeout)
	addr := net.JoinHostPort("127.0.0.1", strconv.Itoa(port))
	for {
		d := net.Dialer{Timeout: 500 * time.Millisecond}
		conn, err := d.DialContext(ctx, "tcp", addr)
		if err == nil {
			_ = conn.Close()
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("port %d did not open within %s", port, browserFirefoxWaitTimeout)
		}
		select {
		case <-time.After(200 * time.Millisecond):
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// connectSession connects to Firefox BiDi, applying the
// auto-launch rules above on dial refusal. A non-empty
// fallback text means the action was handed to the launch
// chain instead (navigate only) and there is no connection.
func (t *browserTool) connectSession(ctx context.Context, a browserargs.Args, port int, intercept bool) (browserSessionConn, string, error) {
	conn, err := connectBiDi(ctx, ctx, port, t.sessionGuard(), intercept, approvedOrigin875(a))
	if err == nil {
		return conn, "", nil
	}
	if !errors.Is(err, syscall.ECONNREFUSED) {
		// Something is listening but BiDi failed: not a
		// launch problem, keep the original honest error.
		return nil, "", t.sessionError("execution",
			"cannot reach Firefox BiDi on 127.0.0.1:%d (%v): start Firefox with --remote-debugging-port %d", port, err, port)
	}
	if !t.deps.AccessMode.Full() {
		return nil, "", t.sessionError("execution",
			"cannot reach Firefox BiDi on 127.0.0.1:%d (%v): nothing is listening there and auto-launching Firefox needs full access (default access never launches Firefox); start Firefox with --remote-debugging-port %d, or switch to full access (orion access-mode full) and retry", port, err, port)
	}
	if t.firefoxRunning() {
		msg := fmt.Sprintf("Firefox is already running but nothing listens on BiDi port %d (it was started without --remote-debugging-port %d), so the session cannot be driven; a second Firefox on the same profile would only hand off to the running one and never open the port", port, port)
		if a.Action == "navigate" {
			fb, ferr := t.launchURL(ctx, strings.TrimSpace(a.URL))
			if ferr == nil {
				return nil, fmt.Sprintf("Browser session fallback: %s. Handed the URL to the real-browser launch chain instead: %s. That result's verification and claim limit are binding — do not claim the URL/window/tab opened beyond them, and no session snapshot/click is possible until Firefox runs with --remote-debugging-port %d.", msg, fb, port), nil
			}
			return nil, "", t.sessionError("execution",
				"%s; the launch-chain fallback also failed (%v); restart Firefox with --remote-debugging-port %d to enable session control", msg, ferr, port)
		}
		return nil, "", t.sessionError("execution",
			"%s; restart Firefox with --remote-debugging-port %d to enable session control", msg, port)
	}
	if lerr := t.launchFirefox(ctx, port); lerr != nil {
		return nil, "", t.sessionError("execution",
			"cannot reach Firefox BiDi on 127.0.0.1:%d and auto-launch of Firefox (--remote-debugging-port %d, same profile) failed: %v", port, port, lerr)
	}
	if werr := waitBiDiPort(ctx, port); werr != nil {
		return nil, "", t.sessionError("execution",
			"auto-launch started Firefox (--remote-debugging-port %d, same profile) but its BiDi port never opened: %v; check the Firefox window for a profile/startup prompt, then retry", port, werr)
	}
	conn, err = connectBiDi(ctx, ctx, port, t.sessionGuard(), intercept, approvedOrigin875(a))
	if err != nil {
		return nil, "", t.sessionError("execution",
			"auto-launch started Firefox and BiDi port %d opened, but connecting still failed (%v); not retrying again — snapshot again to see the current state", port, err)
	}
	return conn, "", nil
}
