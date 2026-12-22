package tools

// r875 tabhold875 (login-cancel benchmark readiness, audit
// 2026-12-22 finding 3 correct-tab readback): connectBiDi
// picked tree.Contexts[0] unconditionally, so when the
// account tab was not first every benchmark leg refused
// "tab no longer on approved origin" even though a unique
// tab on exactly that origin was open, and navigate hijacked
// the unrelated first tab instead of reusing the account tab.
//
// Pure platform-independent core (Windows-ready): the action
// already carries its approved origin (expect_origin for
// click/type/scroll/chain/verify/enter_code, the URL origin
// for navigate) — tab choice binds to that, nothing new is
// model-supplied and no tab list is disclosed. A unique
// context whose URL origin exactly equals the approved
// origin wins; zero/multiple matches, no approved origin
// (snapshot), or unparseable tab URLs keep the first-tab
// behaviour byte-identical. Post-connect origin re-checks
// are unchanged, so a tab that moved between getTree and
// the action still refuses generically.

import (
	"strings"

	"github.com/irfan/orion/internal/browserargs"
)

// tabContext875 is one BiDi browsing context from getTree.
type tabContext875 struct {
	Context string `json:"context"`
	URL     string `json:"url"`
}

// approvedOrigin875 is the origin this action was already
// approved for, or "" when it carries none (snapshot).
func approvedOrigin875(a browserargs.Args) string {
	if a.ExpectOrigin != "" {
		return a.ExpectOrigin
	}
	if a.Action == "navigate" {
		if origin, err := browserargs.OriginOf(strings.TrimSpace(a.URL)); err == nil {
			return origin
		}
	}
	return ""
}

// chooseTab875 picks the unique approved-origin tab, else
// the first tab exactly as before r875.
func chooseTab875(contexts []tabContext875, wantOrigin string) tabContext875 {
	if wantOrigin == "" || len(contexts) == 0 {
		return contexts[0]
	}
	match, matches := -1, 0
	for i, c := range contexts {
		if origin, err := browserargs.OriginOf(c.URL); err == nil && origin == wantOrigin {
			match, matches = i, matches+1
		}
	}
	if matches == 1 {
		return contexts[match]
	}
	return contexts[0]
}
