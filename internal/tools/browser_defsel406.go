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
// the standalone/chain type guards. Standalone type is
// untouched. Cross-origin landing never reaches resolve: the
// chain origin re-check runs first, as before.

import (
	"strings"

	"github.com/irfan/orion/internal/accessmode"
)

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
