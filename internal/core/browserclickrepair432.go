package core

// r432 lane A clickrepair: Atlas 911f0ee3 live FAIL 128,843 tok,
// 11 steps, "click needs selector or text" x3, type/click/title
// NOT done (chaindet429 main defc1e01 deployed).
//
// Root cause, two halves (claim note r432, verified in code):
// (a) synthesizeChain409 only rewrites navigate/extract/auto
// calls carrying a URL; a standalone click{}/type shape on an
// armed turn was never completed from extracted owner intent and
// died in browserargs with no steering repair.
// (b) complex/flow classification read requested action shape /
// tool name only, with no validity check: the first
// never-executed invalid click latched complexFlow, exited the
// 25,000 simple-browser budget, and claimed the 131,072
// interactive grace for the remaining steps. Classification bug,
// not ceiling bug.
//
// Fix (a): deterministic standalone repair at the same pre-gate
// seam as synth409, so history, approval card and execution show
// the same repaired call. Owner intent only (cs value/label,
// already secret-refused at extraction); model stray value/text
// converts only when it equals extracted intent; missing
// expect_origin fills only from this turn's last successful
// browser origin (card shows it first, tool re-checks the tab
// origin before acting — approval stays URL-bound, a moved tab
// refuses). Cross-origin legs never synthesize. Repaired args
// must pass browserargs.Parse or repair is refused. Once per leg
// kind per turn; never after a gate-denied chain (cf.chainDenied
// distinguishes denial from the success that also sets
// chainDone, so split type-then-click still repairs its click).
// Read-only turns and already-valid calls are byte-identical.
//
// Fix (b): validity-aware latch — complex/flow classification
// counts only Parse-valid browser calls (ground/screenshot/input
// unchanged). Invalid browser calls neither latch complex, claim
// grace, nor exempt the 25k backstop; valid-but-failed
// interactive work still latches (login grace preserved). The
// second invalid browser call in a turn trips the fail-loop
// guard terminally instead of burning a third prompt.

import (
	"encoding/json"
	"strings"

	"github.com/irfan/orion/internal/browserargs"
	"github.com/irfan/orion/internal/permissions"
	"github.com/irfan/orion/internal/tools"
)

// validBrowserCall432 reports whether a browser call passes the
// real argument contract (browserargs.Parse) — the same validity
// the gate card and the tool enforce.
func validBrowserCall432(name, arguments string) bool {
	if permissions.NormalizeToolName(name) != "browser" {
		return false
	}
	_, err := browserargs.Parse([]byte(arguments))
	return err == nil
}

// invalidBrowserCall432 reports a browser call the tool can
// never execute as sent.
func invalidBrowserCall432(name, arguments string) bool {
	return permissions.NormalizeToolName(name) == "browser" &&
		!validBrowserCall432(name, arguments)
}

// validComplexCall432 is complexInteractiveCall with validity:
// an invalid browser call is no-progress, not a complex step.
func validComplexCall432(name, arguments string) bool {
	if permissions.NormalizeToolName(name) == "browser" {
		return complexInteractiveCall(name, arguments) &&
			validBrowserCall432(name, arguments)
	}
	return complexInteractiveCall(name, arguments)
}

// validInteractiveCall432 is interactiveFlowTool with validity:
// only a Parse-valid browser call claims the interactive grace
// ceiling; desktop tools are unchanged.
func validInteractiveCall432(name, arguments string) bool {
	if permissions.NormalizeToolName(name) == "browser" {
		return validBrowserCall432(name, arguments)
	}
	return interactiveFlowTool(name)
}

// recordOrigin432 folds one successful browser call into the
// turn's last known origin, for expect_origin repair fill. Only
// http(s) origins are kept; the approval card names the filled
// origin and the tool refuses if the tab has moved, so a stale
// origin fails closed, never clicks another site.
func (s *toolTurnState) recordOrigin432(toolName, arguments string) {
	if permissions.NormalizeToolName(toolName) != "browser" {
		return
	}
	a, err := browserargs.Parse([]byte(arguments))
	if err != nil {
		return
	}
	raw := a.URL
	if raw == "" {
		raw = a.ExpectOrigin
	}
	if raw == "" || raw == "about:blank" {
		return
	}
	if origin, err := browserargs.OriginOf(raw); err == nil {
		s.lastOrigin432 = origin
	}
}

// recordInvalidBrowser432 counts one failed invalid browser
// call; the second in a turn trips the fail-loop guard (r431
// item 3) so a malformed-shape loop ends instead of re-sending
// the prompt until the same-error threshold.
func (s *toolTurnState) recordInvalidBrowser432(toolName, arguments, resultText string) {
	if !invalidBrowserCall432(toolName, arguments) {
		return
	}
	s.invalidBrowser432++
	if s.invalidBrowser432 >= 2 && s.tripped == nil {
		s.tripped = &FailLoopError{
			Tool:      tools.BoundEchoedName(permissions.NormalizeToolName(toolName)),
			Attempts:  s.invalidBrowser432,
			LastError: boundFailText(resultText),
			SameError: true,
		}
	}
}

// canonicalOrigin436 (r436) canonicalises a malformed
// expect_origin the model emitted: path/query form, bare host,
// or a copied snapshot "Origin: <url> (...)" line. Returns ""
// when no http(s) origin can be read. The approval card shows
// the canonical origin and the tool re-checks the tab origin
// before acting, so canonicalising never widens the binding.
func canonicalOrigin436(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" || raw == "about:blank" {
		return ""
	}
	if origin, err := browserargs.OriginOf(raw); err == nil {
		return origin
	}
	if !strings.Contains(raw, "://") && !strings.ContainsAny(raw, " \t") {
		if origin, err := browserargs.OriginOf("https://" + raw); err == nil {
			return origin
		}
	}
	for _, scheme := range []string{"https://", "http://"} {
		if i := strings.Index(raw, scheme); i >= 0 {
			tok := raw[i:]
			if j := strings.IndexAny(tok, " \t)\""); j >= 0 {
				tok = tok[:j]
			}
			if origin, err := browserargs.OriginOf(tok); err == nil {
				return origin
			}
		}
	}
	return ""
}

// repairStandalone432 completes one standalone click/type (or
// stray value/text) call from extracted owner intent. Returns
// the new arguments, or "" to leave the call untouched.
func (s *toolTurnState) repairStandalone432(toolName, arguments string) string {
	if !s.cf.armed || s.cf.chainDenied {
		return ""
	}
	if s.cs.value == "" && s.cs.label == "" {
		return ""
	}
	if permissions.NormalizeToolName(toolName) != "browser" {
		return ""
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal([]byte(arguments), &fields); err != nil {
		return ""
	}
	field := func(k string) string {
		var v string
		if raw, ok := fields[k]; ok && json.Unmarshal(raw, &v) == nil {
			return v
		}
		return ""
	}
	present := func(k string) bool {
		_, ok := fields[k]
		return ok
	}
	set := func(k, v string) bool {
		raw, err := json.Marshal(v)
		if err != nil {
			return false
		}
		fields[k] = raw
		return true
	}
	// finish validates the repaired shape against the real
	// contract; anything still invalid is not a repair.
	finish := func(markClick, markType bool) string {
		// r436: fields that cannot ride the approval card for
		// the repaired action drop here (unknown keys, stray
		// direction/expect_origin/max_chars); cross-origin
		// expect_origin is refused by callers before finish.
		act := strings.ToLower(strings.TrimSpace(field("action")))
		for k := range fields {
			switch k {
			case "action", "url", "selector", "text", "value", "wait_ms":
			case "direction":
				if act != "scroll" {
					delete(fields, k)
				}
			case "expect_origin":
				if act != "click" && act != "type" && act != "scroll" {
					delete(fields, k)
				}
			case "max_chars":
				if act == "click" || act == "type" || act == "scroll" {
					delete(fields, k)
				}
			default:
				delete(fields, k)
			}
		}
		out, err := json.Marshal(fields)
		if err != nil {
			return ""
		}
		if _, err := browserargs.Parse(out); err != nil {
			return ""
		}
		if markClick {
			s.repairedClick432 = true
		}
		if markType {
			s.repairedType432 = true
		}
		return string(out)
	}
	// fillOrigin binds a standalone leg to the turn's last known
	// origin when the model omitted expect_origin.
	fillOrigin := func() (ok, changed bool) {
		if raw := strings.TrimSpace(field("expect_origin")); raw != "" {
			// r436: malformed non-empty origin canonicalises
			// instead of dying in Parse (Atlas 4948eea class).
			canon := canonicalOrigin436(raw)
			if canon == "" {
				return false, false
			}
			if canon == raw {
				return true, false
			}
			return set("expect_origin", canon), true
		}
		if s.lastOrigin432 == "" {
			return false, false
		}
		return set("expect_origin", s.lastOrigin432), true
	}
	// dropStrayURL removes a url field riding on a standalone
	// leg only when it names the bound origin; a different
	// origin is a cross-origin leg and refuses repair.
	dropStrayURL := func() (ok, changed bool) {
		url := strings.TrimSpace(field("url"))
		if url == "" {
			if present("url") {
				delete(fields, "url")
				return true, true
			}
			return true, false
		}
		origin, err := browserargs.OriginOf(url)
		if err != nil {
			return false, false
		}
		bound := canonicalOrigin436(field("expect_origin"))
		if bound == "" {
			bound = s.lastOrigin432
		}
		if bound == "" || origin != bound {
			return false, false
		}
		delete(fields, "url")
		return true, true
	}
	action0 := strings.ToLower(strings.TrimSpace(field("action")))
	if action0 == "snapshot" {
		// r436 (Atlas 4948eea): snapshot+expect_origin (or
		// url/value/text/selector) is Parse-invalid and had
		// no repair case; x2 tripped the fail loop with legs
		// undone. Pre-chain, it becomes the one-call chain
		// bound to the named/known origin; otherwise it
		// strips to a plain valid snapshot. A plain valid
		// snapshot is byte-identical.
		stray := present("expect_origin") || present("url") ||
			present("value") || present("text") || present("selector") ||
			present("direction")
		if !stray {
			return ""
		}
		origin := canonicalOrigin436(field("expect_origin"))
		if origin == "" {
			if o, err := browserargs.OriginOf(strings.TrimSpace(field("url"))); err == nil {
				origin = o
			}
		}
		if origin == "" {
			origin = s.lastOrigin432
		}
		if origin != "" && !s.cf.chainDone && !s.repairedClick432 && !s.repairedType432 {
			keep := map[string]json.RawMessage{}
			for _, k := range []string{"max_chars", "wait_ms"} {
				if raw, ok := fields[k]; ok {
					keep[k] = raw
				}
			}
			fields = keep
			if !set("action", "navigate") || !set("url", origin+"/") {
				return ""
			}
			if s.cs.value != "" && !set("value", s.cs.value) {
				return ""
			}
			if s.cs.label != "" && !set("text", s.cs.label) {
				return ""
			}
			out := finish(true, true)
			if out != "" {
				s.cs.done = true
			}
			return out
		}
		for _, k := range []string{"expect_origin", "url", "value", "text", "selector", "direction"} {
			delete(fields, k)
		}
		return finish(false, false)
	}
	if action0 == "scroll" {
		// r436: scroll origin canonicalises like click/type;
		// direction guard below used to refuse any repair.
		changed := present("value") || present("text") || present("max_chars")
		delete(fields, "value")
		delete(fields, "text")
		delete(fields, "max_chars")
		if ok, urlChanged := dropStrayURL(); !ok {
			return ""
		} else if urlChanged {
			changed = true
		}
		if ok, originChanged := fillOrigin(); !ok {
			return ""
		} else if originChanged {
			changed = true
		}
		if !changed {
			return ""
		}
		return finish(false, false)
	}
	if present("direction") && strings.TrimSpace(field("direction")) != "" {
		return "" // scroll intent is not a click/type leg
	}
	strayChanged := present("direction") || present("max_chars")
	delete(fields, "direction")
	delete(fields, "max_chars") // read cap; never rides a leg card

	action := strings.ToLower(strings.TrimSpace(field("action")))
	switch action {
	case "click":
		if s.repairedClick432 {
			return ""
		}
		changed := strayChanged
		if v := field("value"); strings.TrimSpace(v) != "" {
			// Stray value on click: type intent mislabelled,
			// convertible only when it is the owner's value.
			if v != s.cs.value || s.repairedType432 ||
				strings.TrimSpace(field("selector")) != "" ||
				strings.TrimSpace(field("text")) != "" {
				return ""
			}
			delete(fields, "value")
			delete(fields, "selector")
			delete(fields, "text")
			if ok, _ := dropStrayURL(); !ok || !set("action", "type") ||
				!set("value", s.cs.value) {
				return ""
			}
			if ok, _ := fillOrigin(); !ok {
				return ""
			}
			return finish(false, true)
		}
		if present("value") {
			changed = true
		}
		delete(fields, "value")
		if ok, urlChanged := dropStrayURL(); !ok {
			return ""
		} else if urlChanged {
			changed = true
		}
		selector := strings.TrimSpace(field("selector"))
		text := strings.TrimSpace(field("text"))
		switch {
		case selector != "" && text != "":
			if text != s.cs.label {
				return ""
			}
			delete(fields, "selector")
			changed = true
		case selector == "" && text == "":
			if s.cs.label == "" || !set("text", s.cs.label) {
				return ""
			}
			delete(fields, "selector")
			changed = true
		case text == "":
			if present("text") {
				changed = true
			}
			delete(fields, "text") // empty text beside selector
		default:
			if present("selector") {
				changed = true
			}
			delete(fields, "selector") // empty selector beside text
		}
		if ok, originChanged := fillOrigin(); !ok {
			return ""
		} else if originChanged {
			changed = true
		}
		if !changed {
			return "" // already valid; byte-identical
		}
		return finish(true, false)
	case "type":
		if s.repairedType432 {
			return ""
		}
		changed := strayChanged
		if text := strings.TrimSpace(field("text")); text != "" {
			// Stray click label on type: the click leg stays
			// for its own call; only the owner's label drops.
			if text != s.cs.label {
				return ""
			}
			delete(fields, "text")
			changed = true
		} else if present("text") {
			delete(fields, "text")
			changed = true
		}
		if ok, urlChanged := dropStrayURL(); !ok {
			return ""
		} else if urlChanged {
			changed = true
		}
		if !present("value") {
			if s.cs.value == "" || !set("value", s.cs.value) {
				return ""
			}
			changed = true
		} else if v := field("value"); v != "" && chainSecretValue423.MatchString(v) {
			return "" // never enable a secret-looking typed value
		}
		if present("selector") && strings.TrimSpace(field("selector")) == "" {
			delete(fields, "selector") // defsel path, not empty target
			changed = true
		}
		if ok, originChanged := fillOrigin(); !ok {
			return ""
		} else if originChanged {
			changed = true
		}
		if !changed {
			return ""
		}
		return finish(false, true)
	case "extract", "auto", "":
		// Value/text legs on a read shape: convert to the
		// navigate chain only on the same origin (synth409
		// refuses this shape when expect_origin rides along).
		url := strings.TrimSpace(field("url"))
		if url == "" || url == "about:blank" ||
			strings.TrimSpace(field("selector")) != "" {
			return ""
		}
		if strings.TrimSpace(field("value")) == "" &&
			strings.TrimSpace(field("text")) == "" &&
			!present("expect_origin") {
			return "" // plain read; synth/read-only path owns it
		}
		// r436: plain extract/auto+expect_origin converts to
		// the chain too (synth refuses this shape outright).
		if origin := strings.TrimSpace(field("expect_origin")); origin != "" {
			urlOrigin, err := browserargs.OriginOf(url)
			if err != nil || urlOrigin != canonicalOrigin436(origin) {
				return "" // cross-origin legs never synthesize
			}
			delete(fields, "expect_origin")
		}
		if strings.TrimSpace(field("value")) == "" && s.cs.value != "" {
			if !set("value", s.cs.value) {
				return ""
			}
		}
		if strings.TrimSpace(field("text")) == "" && s.cs.label != "" {
			if !set("text", s.cs.label) {
				return ""
			}
		}
		delete(fields, "selector")
		if !set("action", "navigate") {
			return ""
		}
		return finish(true, true)
	case "navigate":
		// Synth409 owns the first navigate; repair covers the
		// repeat plain navigate after a failed synth chain
		// (cs.done) while legs are still undone.
		if s.cf.chainDone {
			return ""
		}
		url := strings.TrimSpace(field("url"))
		if url == "" || url == "about:blank" {
			return ""
		}
		changed := false
		if origin := strings.TrimSpace(field("expect_origin")); origin != "" {
			// r436: same-origin stray expect_origin strips
			// (finish); cross-origin refuses, fail closed.
			urlOrigin, err := browserargs.OriginOf(url)
			if err != nil || urlOrigin != canonicalOrigin436(origin) {
				return ""
			}
			changed = true
		}
		if strings.TrimSpace(field("value")) == "" && s.cs.value != "" {
			if !set("value", s.cs.value) {
				return ""
			}
			changed = true
		}
		if strings.TrimSpace(field("text")) == "" && s.cs.label != "" {
			if !set("text", s.cs.label) {
				return ""
			}
			changed = true
		}
		if present("selector") && strings.TrimSpace(field("selector")) == "" {
			delete(fields, "selector")
			changed = true
		}
		if !changed {
			return ""
		}
		return finish(true, true)
	}
	return ""
}
