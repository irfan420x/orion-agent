package tools

// AT-SPI action click (atspiclick560, Atlas pivot 4b193ee7):
// the click path where no KWin cursor oracle exists. On GNOME
// Wayland the compositor never exposes a cursor position to
// clients, so the closed-loop ydotool move can never run and
// every pointer op died in readCursor. AT-SPI Action actuates
// the grounded element directly — no cursor, no ydotool
// daemon — the same shape as set_text's EditableText path
// (atspiact308): a separate embedded helper re-walks the tree,
// requires exactly one SHOWING role+name match, and runs the
// element's click/press/activate action. do_action's return is
// a hint the action was dispatched, never proof of effect:
// the caller reports click_verified=false with a verify
// warning. Failures carry the helper's reason verbatim.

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

//go:embed atspi_click560.py
var atspiClickHelperSource string

const atspiClickHelperFile = "atspi-click-helper.py"

type atspiClickRequest struct {
	Role   string `json:"role"`
	Name   string `json:"name"`
	Clicks int    `json:"clicks"`
}

type atspiClickResult struct {
	Acted  bool   `json:"acted"`
	Action string `json:"action"`
	Clicks int    `json:"clicks"`
}

// defaultRunAtspiClick installs and runs the helper. The
// request travels on stdin, never argv. Env is scrubbed like
// the set-text helper's (session bus kept, credentials never),
// and the process-group/WaitDelay discipline mirrors it
// (r334: a one-shot helper has no legitimate surviving
// descendant; output is read via snapshot()).
func (t *inputTool) defaultRunAtspiClick(ctx context.Context, req atspiClickRequest) (atspiClickResult, error) {
	helperPath, err := installEmbeddedHelper(t.homeDir, atspiClickHelperFile, atspiClickHelperSource)
	if err != nil {
		return atspiClickResult{}, fmt.Errorf("cannot install the AT-SPI click helper: %v", err)
	}
	payload, err := json.Marshal(req)
	if err != nil {
		return atspiClickResult{}, fmt.Errorf("cannot encode the click request: %v", err)
	}
	hctx, cancel := context.WithTimeout(ctx, groundHelperTimeout)
	defer cancel()
	// groundpath1234: resolve python3 against the child env's
	// PATH (~/.local/bin guaranteed, path1216), not the daemon
	// PATH. Scrub runs first — no secret can return.
	env := shellEnv1216(scrubEnvKeeping("DBUS_SESSION_BUS_ADDRESS"))
	pyPath, err := lookPathInEnv1227("python3", env)
	if err != nil {
		return atspiClickResult{}, fmt.Errorf("cannot start the AT-SPI click helper: %v", err)
	}
	cmd := exec.Command(pyPath, helperPath)
	cmd.Env = env
	launchargs.Group(cmd)
	cmd.Stdin = bytes.NewReader(payload)
	stdout := &cappedWriter{buf: &bytes.Buffer{}, limit: 16 * 1024}
	stderr := &cappedWriter{buf: &bytes.Buffer{}, limit: 16 * 1024}
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	cmd.WaitDelay = 2 * time.Second
	if err := cmd.Start(); err != nil {
		return atspiClickResult{}, fmt.Errorf("cannot start the AT-SPI click helper: %v", err)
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
		return atspiClickResult{}, fmt.Errorf("AT-SPI click helper timed out after %v: the click may or may not have landed — verify on screen before retrying", groundHelperTimeout)
	case err := <-done:
		killGroup()
		if err != nil {
			reason, _, _ := stderr.snapshot()
			reason = strings.TrimSpace(reason)
			if reason == "" {
				reason = err.Error()
			}
			return atspiClickResult{}, fmt.Errorf("%s", reason)
		}
	}
	out, _, _ := stdout.snapshot()
	var res atspiClickResult
	if err := json.Unmarshal([]byte(out), &res); err != nil {
		return atspiClickResult{}, fmt.Errorf("AT-SPI click helper output does not parse: %v", err)
	}
	if !res.Acted {
		return atspiClickResult{}, fmt.Errorf("AT-SPI click helper reported the action was not dispatched")
	}
	return res, nil
}
