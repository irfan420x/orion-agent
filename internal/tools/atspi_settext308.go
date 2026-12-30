package tools

// AT-SPI set-and-verify (atspiact308): the desktop actuation
// fallback that needs no ydotool daemon and no cursor. The
// ground helper stays read-only (its contract is pinned); this
// separate embedded helper re-walks the tree, requires exactly
// one SHOWING role+name match, refuses credential fields,
// sets via EditableText, and reads back via Text, comparing
// inside the helper so the field's value never leaves it.
// Verified means exact read-back match — the set call's own
// return is a hint, never proof. Failures carry the helper's
// reason verbatim (fail-fast, no retry, no guessing).

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"os/exec"
	"strings"
	"syscall"
	"time"

	"github.com/irfan/orion/internal/launchargs"
)

//go:embed atspi_settext308.py
var atspiSetTextHelperSource string

const atspiSetTextHelperFile = "atspi-settext-helper.py"

type atspiSetTextRequest struct {
	Role string `json:"role"`
	Name string `json:"name"`
	Text string `json:"text"`
}

type atspiSetTextResult struct {
	Verified      bool   `json:"verified"`
	SetRunes      int    `json:"set_runes"`
	ReadBackRunes int    `json:"readback_runes"`
	Reason        string `json:"reason,omitempty"`
}

// defaultRunAtspiSetText installs and runs the helper. The
// request (including the text) travels on stdin, never argv:
// argv is world-readable via /proc. Env is scrubbed like the
// ground helper's (session kept, credentials never).
func (t *inputTool) defaultRunAtspiSetText(ctx context.Context, req atspiSetTextRequest) (atspiSetTextResult, error) {
	helperPath, err := installEmbeddedHelper(t.homeDir, atspiSetTextHelperFile, atspiSetTextHelperSource)
	if err != nil {
		return atspiSetTextResult{}, fmt.Errorf("cannot install the AT-SPI set-text helper: %v", err)
	}
	payload, err := json.Marshal(req)
	if err != nil {
		return atspiSetTextResult{}, fmt.Errorf("cannot encode the set-text request: %v", err)
	}
	hctx, cancel := context.WithTimeout(ctx, groundHelperTimeout)
	defer cancel()
	// groundpath1234: resolve python3 against the child env's
	// PATH (~/.local/bin guaranteed, path1216), not the daemon
	// PATH. Scrub runs first — no secret can return.
	env := shellEnv1216(scrubEnvKeeping("DBUS_SESSION_BUS_ADDRESS"))
	pyPath, err := lookPathInEnv1227("python3", env)
	if err != nil {
		return atspiSetTextResult{}, fmt.Errorf("cannot start the AT-SPI set-text helper: %v", err)
	}
	cmd := exec.Command(pyPath, helperPath)
	cmd.Env = env
	launchargs.Group(cmd)
	cmd.Stdin = bytes.NewReader(payload)
	stdout := &cappedWriter{buf: &bytes.Buffer{}, limit: 16 * 1024}
	stderr := &cappedWriter{buf: &bytes.Buffer{}, limit: 16 * 1024}
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	// r334: timeout-only kill orphaned grandchildren when the
	// helper exited first (pipe-detached on a clean verified
	// return, pipe-holding blocking Wait on pipe EOF until
	// the grandchild exited or the full 10s timeout fired) —
	// the last WaitDelay-less actuation helper, same class as
	// ground r326 / launch scan r333. WaitDelay bounds the
	// pipe wait at 2s after the helper exits; the group is
	// killed unconditionally before every return below
	// (ESRCH-safe; a one-shot set-text helper has no
	// legitimate surviving descendant). Output is read via
	// snapshot(): after WaitDelay expiry a copy goroutine may
	// still write, so direct buffer reads would race.
	cmd.WaitDelay = 2 * time.Second
	if err := cmd.Start(); err != nil {
		return atspiSetTextResult{}, fmt.Errorf("cannot start the AT-SPI set-text helper: %v", err)
	}
	killGroup := func() {
		if cmd.Process != nil {
			_ = launchargs.Signal(-cmd.Process.Pid, syscall.SIGKILL)
		}
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case <-hctx.Done():
		killGroup()
		<-done
		killGroup()
		return atspiSetTextResult{}, fmt.Errorf("AT-SPI set-text helper timed out after %v: the text may or may not have been set — verify on screen before retrying", groundHelperTimeout)
	case err := <-done:
		killGroup()
		if err != nil {
			reason, _, _ := stderr.snapshot()
			reason = strings.TrimSpace(reason)
			if reason == "" {
				reason = err.Error()
			}
			// Verbatim helper reason (bounded by the cap).
			return atspiSetTextResult{}, fmt.Errorf("%s", reason)
		}
	}
	out, _, _ := stdout.snapshot()
	var res atspiSetTextResult
	if err := json.Unmarshal([]byte(out), &res); err != nil {
		return atspiSetTextResult{}, fmt.Errorf("AT-SPI set-text helper output does not parse: %v", err)
	}
	return res, nil
}
