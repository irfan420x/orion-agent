package tools

// r406 lane A: default selector fallback for the navigate
// chain (Atlas 1ea7aa92: model sent value+text with no
// selector, parser refused invalid_args, type/click/title not
// done at 20641 tokens). When Parse flags DefaultSelector406,
// the chain executor resolves the search box in-page —
// textarea[name=q] first, else input[name=q] (Atlas order) —
// and only on exactly one VISIBLE match for the candidate it
// picks; a preferred candidate with 2+ visible matches is
// ambiguous and refuses rather than guessing, and no visible
// candidate refuses too. The resolved selector is one of the
// two constants (re-validated Go-side) and then runs the
// EXISTING type script, so origin, credential/password,
// editable/disabled/readOnly and readback guards are exactly
// the standalone/chain type guards. Cross-origin landing never
// reaches resolve: the chain origin re-check runs first, as
// before.
//
// r432: standalone type value-without-selector takes the same
// path (Atlas 911f0ee3 standalone click/type loop) via
// resolveDefselType432, bound to the approved expect_origin;
// the resolve script's originGuard refuses a moved tab before
// any field is read, and the type script re-checks origin +
// credential/editable guards on the resolved constant selector.

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/irfan/orion/internal/accessmode"
	"github.com/irfan/orion/internal/browserargs"
)

// resolveDefselType432 returns the selector a standalone type
// call must fill: the explicit selector unchanged (no evaluate),
// or the defsel406-resolved constant for a value-without-
// selector call. Ambiguous/absent default and any unexpected
// selector from the page refuse before typing.
func (t *browserTool) resolveDefselType432(ctx context.Context, conn browserSessionConn, a browserargs.Args) (string, error) {
	if !a.DefaultSelector406 {
		return a.Selector, nil
	}
	raw, err := conn.evaluate(ctx, browserDefsel406ResolveScriptForMode(t.deps.AccessMode, a.ExpectOrigin))
	if err != nil {
		return "", t.sessionError("execution",
			"type via %s: default selector resolve: %v; type not attempted; snapshot before retrying", conn.engine(), err)
	}
	var res struct {
		OK       bool   `json:"ok"`
		Error    string `json:"error"`
		Selector string `json:"selector"`
	}
	if err := json.Unmarshal([]byte(raw), &res); err != nil {
		return "", t.sessionError("execution",
			"type via %s: default selector resolve: undecodable page reply; type not attempted; snapshot before retrying", conn.engine())
	}
	if !res.OK {
		return "", t.sessionError("denied", "type refused: %s", sanitizeSessionField(res.Error, 300))
	}
	if res.Selector != browserDefsel406Candidates[0] && res.Selector != browserDefsel406Candidates[1] {
		return "", t.sessionError("execution",
			"type via %s: default selector resolve returned an unexpected selector; type not attempted; snapshot before retrying", conn.engine())
	}
	return res.Selector, nil
}

// browserDefsel406Candidates in Atlas preference order.
var browserDefsel406Candidates = []string{"textarea[name=q]", "input[name=q]"}

// browserDefsel406ResolveScript returns {ok:true,selector} or
// {ok:false,error}. Counting stops at 2 visible matches per
// candidate, so a hostile page cannot make the scan unbounded
// beyond querySelectorAll materialising name=q matches.
func browserDefsel406ResolveScript(expectOrigin string) string {
	return browserDefsel406ResolveScriptForMode(accessmode.Default, expectOrigin)
}

func browserDefsel406ResolveScriptForMode(mode accessmode.Mode, expectOrigin string) string {
	find := browserPageGuardScript
	if mode.Full() {
		find = strings.Replace(find,
			"const allowPrivatePage = false;", "const allowPrivatePage = true;", 1)
	}
	return `(() => { /*defsel406*/` + find + `
  const originErr = originGuard(` + jsLiteral(expectOrigin) + `);
  if (originErr) return JSON.stringify({ok: false, error: originErr});
  const blocked = pageGuard();
  if (blocked) return JSON.stringify({ok: false, error: blocked});
  for (const selector of ["textarea[name=q]", "input[name=q]"]) {
    let els;
    try { els = document.querySelectorAll(selector); } catch (e) {
      return JSON.stringify({ok: false, error: "default selector " + selector + " could not be resolved; snapshot and pass selector explicitly"});
    }
    let visible = 0;
    for (let i = 0; i < els.length && visible < 2; i++) {
      if (vis(els[i])) visible++;
    }
    if (visible === 1) return JSON.stringify({ok: true, selector});
    if (visible > 1) return JSON.stringify({ok: false,
      error: "default selector " + selector + " matches 2+ visible elements; snapshot and pass selector explicitly"});
  }
  return JSON.stringify({ok: false,
    error: "no visible default search box (textarea[name=q] or input[name=q]) on the landed page; snapshot and pass selector explicitly"});
})()`
}
