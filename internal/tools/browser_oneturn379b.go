package tools

// r379 lane B: navigate+type+click in ONE browser call (Atlas
// d1fb99ee click+type FAIL: 68,019 tokens, nothing done — the
// action layer forced navigate→snapshot→type→click as separate
// model steps, each re-burning the prompt floor, and
// expect_origin forced the snapshot step even for a known site).
//
// Composite fields on the existing navigate action chain the
// existing legs on the same connection: navigate (already
// request-intercepted for the whole connection) → type script
// (origin+credential guards, readback verdict) → click312
// (trusted/legacy, full guard stack) → landing301 → snapshot.
// Approval binds to the navigate URL itself: the card shows url
// + selector + exact value + click target, and the landed tab
// origin must still equal the approved URL origin before any
// type/click runs — a cross-origin redirect performs neither
// leg. No new action name, so session/intercept/approval/budget
// classification is unchanged; plain navigate is byte-identical.
//
// Partial failure returns a compact verdict stating what did and
// did NOT happen plus the snapshot, so the model can act on
// evidence in its next step instead of blind-retrying a bare
// error. Click-ok with unreadable landing keeps landing301
// terminal-unknown (the effect did land).

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/irfan/orion/internal/browserargs"
)

// browserNavigateChain379b runs the chained type/click legs
// after navigate+settle in executeSession and returns the full
// result text (verdict + final snapshot).
func (t *browserTool) browserNavigateChain379b(ctx context.Context, conn browserSessionConn, a browserargs.Args, settle func() error) (string, error) {
	origin, err := browserargs.OriginOf(strings.TrimSpace(a.URL))
	if err != nil {
		return "", t.sessionError("denied", "navigate chain refused: no origin derivable from the approved url")
	}
	head := fmt.Sprintf("Browser session (%s): navigated to %s%s",
		conn.engine(), stripURLSecrets(strings.TrimSpace(a.URL)), browserDialogEvidence319(conn))
	withSnapshot := func(verdict string) (string, error) {
		snap, serr := t.sessionSnapshot(ctx, conn, a.MaxChars)
		if serr != nil {
			return head + verdict + fmt.Sprintf(" Snapshot failed: %v", serr), nil
		}
		return head + verdict + "\n" + snap, nil
	}

	// Origin re-check on the landed page BEFORE any leg reads or
	// acts: approval named this site, a redirect elsewhere
	// performs neither leg (same leak boundary as click N-01 —
	// the verdict names only the approved origin; the snapshot
	// below is the ordinary navigate disclosure).
	loc, err := conn.currentURL(ctx)
	if err != nil {
		return "", t.sessionError("execution",
			"navigate landed but the current page URL could not be read via %s; type/click NOT performed; snapshot again", conn.engine())
	}
	if landed, oerr := browserargs.OriginOf(loc); oerr != nil || landed != origin {
		return withSnapshot(fmt.Sprintf(
			"; type/click NOT performed: the page landed on a different origin than the approved %s (redirect); snapshot below shows where it landed — approve that origin explicitly to act there.", origin))
	}
	if err := t.checkReadablePage(ctx, loc); err != nil {
		return withSnapshot(fmt.Sprintf(
			"; type/click NOT performed: the landed page on %s is not a readable public page.", origin))
	}

	verdict := ""
	if a.ChainType379b() {
		raw, err := conn.evaluate(ctx, browserTypeScriptBound297(t.deps.AccessMode, a.Selector, a.Value, origin, nil))
		if err != nil {
			return "", t.sessionError("execution",
				"navigate landed on %s; type via %s: %v; click not attempted; snapshot before retrying", origin, conn.engine(), err)
		}
		var res struct {
			OK       bool   `json:"ok"`
			Error    string `json:"error"`
			Tag      string `json:"tag"`
			Selector string `json:"selector"`
			Verified *bool  `json:"verified"`
			Held     int    `json:"held"`
			Expected int    `json:"expected"`
		}
		if err := json.Unmarshal([]byte(raw), &res); err != nil {
			return "", t.sessionError("execution",
				"navigate landed on %s; type: undecodable page reply; click not attempted; snapshot before retrying", origin)
		}
		if !res.OK {
			return withSnapshot(fmt.Sprintf(
				"; type NOT performed: %s; click not attempted.", sanitizeSessionField(res.Error, 300)))
		}
		verdict += fmt.Sprintf("; typed into <%s> %s.%s",
			sanitizeSessionField(res.Tag, 32), sanitizeSessionField(res.Selector, 512),
			browserTypeVerdict309(res.Verified, res.Held, res.Expected))
		if err := settle(); err != nil {
			return "", t.sessionError("execution", "%v", err)
		}
	}

	if sel, text, ok := a.ChainClick379b(); ok {
		res, trusted, err := t.browserClick312(ctx, conn,
			browserargs.Args{Action: "click", Selector: sel, Text: text, ExpectOrigin: origin}, nil)
		if err != nil {
			var te *ToolError
			if errors.As(err, &te) && te.Kind == "denied" {
				// In-page refusal: nothing was clicked.
				return withSnapshot(verdict + fmt.Sprintf("; click NOT performed: %v", te.Err))
			}
			return "", err
		}
		if err := settle(); err != nil {
			return "", t.sessionError("execution", "%v", err)
		}
		landed, err := t.browserPostActionLanding301(ctx, conn, "click")
		if err != nil {
			return "", err
		}
		label := sanitizeSessionField(res.Text, 120)
		selector := sanitizeSessionField(res.Selector, 512)
		if label == "" {
			label = selector
		}
		trustedNote := ""
		if trusted {
			trustedNote = " via trusted input"
		}
		verdict += fmt.Sprintf("; clicked <%s> %s (%s)%s.%s%s",
			sanitizeSessionField(res.Tag, 32), label, selector, trustedNote,
			browserClickChecked309(res.Checked), landed+browserDialogEvidence319(conn))
		return withSnapshot(verdict)
	}

	// Type-only chain: landing evidence like standalone type.
	landed, err := t.browserPostActionLanding301(ctx, conn, "type")
	if err != nil {
		return "", err
	}
	return withSnapshot(verdict + landed + browserDialogEvidence319(conn))
}
