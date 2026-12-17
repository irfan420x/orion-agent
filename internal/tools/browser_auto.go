// Package tools — browser auto: one call, ordered modes, honest
// report (owner order 2026-12-14).
//
//  1. headless one-shot Chromium (extract, the SSRF-guarded path)
//  2. the operator's logged-in Firefox session (WebDriver BiDi,
//     only when browser.session.enabled)
//  3. a real browser window opened through the launch chain
//     (xdg-open → gio open → a browser binary → shell nohup)
//
// Each mode is tried at most once per call; the reply says which
// mode worked and, on total failure, names every mode that was
// tried plus the next step. Auto is NOT extract: it is classified
// as a session action by the approval gate, so it prompts on every
// call (an "always allow" earned by extract never covers it).
package tools

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/irfan/orion/internal/browserargs"
)

func (t *browserTool) executeAuto(ctx context.Context, a browserargs.Args) (ToolResult, error) {
	if a.Action != "auto" {
		return ToolResult{}, t.sessionError("invalid_args", "auto called with action %q", a.Action)
	}
	var attempts []string

	// r324b: parent-ctx cancellation is terminal for the ladder.
	// Checked at every leg boundary so a cancelled turn never
	// navigates the operator's tab, auto-launches Firefox, or
	// opens a real browser window after cancellation. A leg's
	// OWN internal timeout (browserToolTimeout /
	// browserSessionTimeout) with a live parent ctx is the
	// designed fallback trigger and still falls through — only
	// ctx.Err() on the parent stops the ladder.
	if cerr := autoCtxDone(ctx, "before headless extract"); cerr != nil {
		return ToolResult{}, cerr
	}
	headless, headlessPage, err := t.executeExtractPage302(ctx, a)
	// Union r355: headless success needs content evidence
	// (empty302) AND a non-wall HTTP status (httpstatus352b:
	// 401/403/429/5xx is a bot-wall/auth/rate-limit/server
	// error page, not the content). Either failing keeps the
	// ladder going to the session / real-window legs.
	headlessStatus := 0
	if headlessPage != nil {
		headlessStatus = headlessPage.HTTPStatus
	}
	if err == nil && !headlessContentless302(headlessPage) && !headlessStatusFallsThrough300(headlessStatus) {
		return ToolResult{Text: "Browser auto: headless extract worked.\n" + headless}, nil
	}
	if cerr := autoCtxDone(ctx, "during headless extract"); cerr != nil {
		return ToolResult{}, cerr
	}
	if err == nil {
		// Rendered but not content: status wall (r352b) takes
		// precedence in the reason, else contentless (r302).
		reason := headlessContentlessReason302
		if headlessStatusFallsThrough300(headlessStatus) {
			reason = fmt.Sprintf("HTTP %d error response (bot wall, auth, rate limit or server error page, not the requested content)", headlessStatus)
		}
		err = errors.New(reason)
		attempts = append(attempts, "headless extract: "+reason)
	} else {
		if autoGuardRefusal(err) && !autoPrivateFallthrough(t, err) {
			return ToolResult{}, autoDenied(err)
		}
		attempts = append(attempts, "headless extract: "+autoErrLine(err))
	}

	sessionReason := "not enabled (browser.session.enabled is false)"
	if t.deps.SessionEnabled {
		sa := a
		sa.Action = "navigate"
		res, serr := t.executeSession(ctx, sa)
		if serr == nil {
			if strings.HasPrefix(res.Text, "Browser session fallback:") {
				// Session could not be driven (Firefox running
				// without the BiDi port); the navigate leg
				// already handed the URL to the launch chain.
				// Say so — never "the Firefox session worked".
				return ToolResult{Text: "Browser auto: headless extract failed (" + autoErrLine(err) +
					"); " + res.Text}, nil
			}
			return ToolResult{Text: "Browser auto: headless extract failed (" + autoErrLine(err) +
				"); the Firefox session worked.\n" + res.Text}, nil
		}
		if errors.Is(serr, errBrowserNavigateMayHaveLanded) {
			// r299: navigate may already have landed in the
			// session tab; falling through would open the
			// same URL again. Terminal-unknown.
			return ToolResult{}, serr
		}
		if cerr := autoCtxDone(ctx, "during the Firefox session leg"); cerr != nil {
			return ToolResult{}, cerr
		}
		if autoGuardRefusal(serr) {
			return ToolResult{}, autoDenied(serr)
		}
		sessionReason = autoErrLine(serr)
		attempts = append(attempts, "firefox session: "+sessionReason)
	} else {
		attempts = append(attempts, "firefox session: "+sessionReason)
	}

	if cerr := autoCtxDone(ctx, "before the real-browser launch"); cerr != nil {
		return ToolResult{}, cerr
	}
	msg, lerr := t.launchURL(ctx, a.URL)
	if lerr == nil {
		return ToolResult{Text: fmt.Sprintf(
			"Browser auto: headless extract failed (%s); the Firefox session was not usable (%s); handed the URL to the real-browser launch chain instead: %s. That result's verification and claim limit are binding — do not claim the URL/window/tab opened beyond them. Use screenshot or ground to see it; if Firefox BiDi is running, browser action=snapshot reads the tab.",
			autoErrLine(err), sessionReason, msg)}, nil
	}
	attempts = append(attempts, "real browser window: "+autoErrLine(lerr))

	return ToolResult{}, &ToolError{Tool: t.Name(), Kind: "execution", Err: fmt.Errorf(
		"browser auto failed for %s. tried: %s. next: check the URL with web_fetch (the page may be unreachable), or open it with shell_exec (xdg-open) and confirm with screenshot/ground; fix the browser config (browser.enabled / browser.session.enabled) before retrying; do not repeat this exact call with the same url",
		redactBrowserURL(a.URL), strings.Join(attempts, " | "))}
}

// autoErrLine flattens a tool error to a one-line, bounded reason
// for the attempts list (never a wall of text in the result).
// r357: leg errors carry browser-supplied text (launch stderr,
// navigation/dialog evidence), so shape like every sibling field:
// sanitizeSessionField maps controls/bidi runes to spaces and caps
// at 240 RUNES — the old \n/\r-only flatten let ANSI/control/bidi
// through and its 240-byte cut could split a multi-byte rune.
// Innocent short ASCII (and long ASCII) is byte-identical.
func autoErrLine(err error) string {
	if err == nil {
		return ""
	}
	msg := err.Error()
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return "timed out/cancelled"
	}
	return sanitizeSessionField(msg, 240)
}

// autoGuardRefusal reports whether err is a guard/SSRF refusal
// (ToolError kind "denied"): such a refusal is terminal for the
// auto ladder — falling back to the session or to a real browser
// window would route around the guard (Atlas review round 1, P2).
func autoGuardRefusal(err error) bool {
	var te *ToolError
	return errors.As(err, &te) && te.Kind == "denied"
}

// autoPrivateFallthrough: in full access a private-target
// extract refusal is NOT terminal (slice 213) — the extract
// guard stays strict, but the session leg is mode-aware and
// may open the main user's own router/localhost, so the ladder
// continues there (the session guard re-checks). Scheme and
// credential refusals stay terminal in both modes, and every
// guard refusal stays terminal in default mode.
func autoPrivateFallthrough(t *browserTool, err error) bool {
	return t.deps.AccessMode.Full() && errors.Is(err, errNonPublicBrowserTarget)
}

// autoCtxDone returns the terminal ladder error when the parent
// ctx is done, nil while it is live. Wraps ctx.Err() so callers
// can errors.Is context.Canceled / DeadlineExceeded; kind
// "timeout" matches the other tools' cancellation reporting.
func autoCtxDone(ctx context.Context, stage string) error {
	if err := ctx.Err(); err != nil {
		return &ToolError{Tool: "browser", Kind: "timeout", Err: fmt.Errorf(
			"browser auto stopped %s: the turn was cancelled or its deadline fired (%w); no further mode was tried after cancellation, so nothing more was navigated or opened; do not repeat this call unless the user asks again",
			stage, err)}
	}
	return nil
}

// autoDenied is the terminal error for a guard refusal: honest,
// names the refusal, says no fallback was attempted and tells the
// model not to retry the same call.
func autoDenied(err error) error {
	return &ToolError{Tool: "browser", Kind: "denied", Err: fmt.Errorf(
		"browser auto refused by the guard: %s. This refusal is terminal — no fallback mode (Firefox session, real browser window) was tried, because a guard refusal must not be routed around. Fix the URL/target; do not repeat this call",
		autoErrLine(err))}
}
