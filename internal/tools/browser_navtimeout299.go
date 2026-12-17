package tools

// r299: a session navigate whose BiDi request was SENT but whose
// outcome is unknown (timeout/cancel awaiting the reply, connection
// lost, or a BiDi error that does not prove navigation never
// started) may already have landed in the operator's tab —
// wait=interactive means the navigation was in flight throughout.
// Classifying it as a plain execution failure invites a blind
// re-navigate of the same URL and, in the auto ladder, a duplicate
// launchURL open. It is terminal-unknown / verified=no instead:
// snapshot again to see where the tab is. Distinct from gap298
// (navigate succeeded, readback failed); both sentinel checks
// union in browser_auto.go, never whole-file promote.
//
// Innocent semantics preserved: guard denial before dial, connect
// failure before navigate is sent, send/marshal failure (frame
// never dispatched), and BiDi refusal codes proving navigation
// never started all keep their existing error and auto fallthrough.

import (
	"context"
	"errors"
	"fmt"
	"strings"
)

var errBrowserNavigateMayHaveLanded = errors.New("browser navigate may have landed")

// browserNavigateMayHaveLanded reports whether a navigate call
// error proves the request was sent but not whether it landed.
// cdpClient.call returns ctx.Err() only from the post-write select,
// "DevTools connection lost" only while awaiting a reply, and
// "BiDi error <code>: ..." only on an error reply.
func browserNavigateMayHaveLanded(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return true
	}
	msg := err.Error()
	if strings.HasPrefix(msg, "DevTools connection lost") {
		return true
	}
	if strings.HasPrefix(msg, "BiDi error ") {
		code, _, _ := strings.Cut(strings.TrimPrefix(msg, "BiDi error "), ":")
		switch strings.TrimSpace(code) {
		case "invalid argument", "no such frame", "no such window",
			"invalid session id", "unsupported operation":
			// Refused before navigation could start: innocent.
			return false
		}
		return true
	}
	return false
}

func browserNavigateMayHaveLandedError(engine, rawURL string, cause error) error {
	return &ToolError{Tool: "browser", Kind: "execution", Err: fmt.Errorf(
		"%w: navigate via %s failed after the request was sent (requested %s; cause: %s); terminal state: unknown; verified=no; do not relaunch or re-navigate the same URL — snapshot again to see where the tab is",
		errBrowserNavigateMayHaveLanded, engine, stripURLSecrets(rawURL),
		sanitizeSessionField(cause.Error(), 200))}
}
