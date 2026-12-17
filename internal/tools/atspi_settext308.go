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
	cmd := exec.Command("python3", helperPath)
	cmd.Env = scrubEnvKeeping("DBUS_SESSION_BUS_ADDRESS")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Stdin = bytes.NewReader(payload)
	stdoutBuf := &bytes.Buffer{}
	stderrBuf := &bytes.Buffer{}
	cmd.Stdout = &cappedWriter{buf: stdoutBuf, limit: 16 * 1024}
	cmd.Stderr = &cappedWriter{buf: stderrBuf, limit: 16 * 1024}
	if err := cmd.Start(); err != nil {
		return atspiSetTextResult{}, fmt.Errorf("cannot start the AT-SPI set-text helper: %v", err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case <-hctx.Done():
		if cmd.Process != nil {
			_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		}
		<-done
		return atspiSetTextResult{}, fmt.Errorf("AT-SPI set-text helper timed out after %v: the text may or may not have been set — verify on screen before retrying", groundHelperTimeout)
	case err := <-done:
		if err != nil {
			reason := strings.TrimSpace(stderrBuf.String())
			if reason == "" {
				reason = err.Error()
			}
			// Verbatim helper reason (bounded by the cap).
			return atspiSetTextResult{}, fmt.Errorf("%s", reason)
		}
	}
	var res atspiSetTextResult
	if err := json.Unmarshal(stdoutBuf.Bytes(), &res); err != nil {
		return atspiSetTextResult{}, fmt.Errorf("AT-SPI set-text helper output does not parse: %v", err)
	}
	return res, nil
}
