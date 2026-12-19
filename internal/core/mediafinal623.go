package core

// r623 mediafinal623 (Atlas 629fdc54 live song FAIL, main
// b5e51df3: 22,883 tok, browser x3, chain rewrote navigate
// repeatedly, budget forced a tool-free final, or-free 400
// "toolcall requires non-empty tools", title redacted, play
// unverified). Root cause: core never observed the mediachain583
// result — mc583.done set only on a model watch-navigate,
// cf.chainDone only on type/click legs, and the r454
// deterministic final parses anchored Page:/Title: headers under
// forceFinalStep only, so the one-line media verdict matched
// nothing. The model was re-prompted after the chain leg and
// navigated again.
//
// Fix (pure core, Windows-ready): the chain rewrites ONCE
// (mediachain583.go), recordMediaOutcome623 folds the executed
// verdict into mc583.final, and agent.go delivers that final at
// the next step boundary BEFORE any provider call — no repeat
// navigate, no tool-free provider final to 400. The title is
// the owner's own requested video: control-stripped and capped,
// never redacted. "Verified" is claimed only when the executor
// verified the title on the watch page; autoplay is never
// claimed. Failure/denial finals are honest and invite no retry.

import (
	"regexp"
	"strconv"
	"strings"

	"github.com/irfan/orion/internal/browserargs"
	"github.com/irfan/orion/internal/permissions"
)

var mediaOpened623 = regexp.MustCompile(`media chain opened first video result ("(?:\\.|[^"\\])*") at (https://www\.youtube\.com/watch\?v=[A-Za-z0-9_-]+)`)

// recordMediaOutcome623 folds one executed media chain call into
// the deterministic final. Only an armed turn's own chain leg
// counts; anything else is untouched.
func (s *toolTurnState) recordMediaOutcome623(toolName, arguments string, failed, gateDenied bool, result string) {
	if s.mc583.query == "" || s.mc583.final != "" {
		return
	}
	if permissions.NormalizeToolName(toolName) != "browser" {
		return
	}
	a, err := browserargs.Parse([]byte(arguments))
	if err != nil || !a.MediaChain583() {
		return
	}
	s.mc583.done = true
	if m := mediaOpened623.FindStringSubmatch(result); m != nil {
		title, uerr := strconv.Unquote(m[1])
		if uerr != nil {
			title = strings.Trim(m[1], `"`)
		}
		title = cleanMediaTitle623(title)
		if title == "" {
			title = "first video result"
		}
		final := "▶ Opened: " + title + "\n" + m[2]
		if strings.Contains(result, "(title verified on the watch page)") {
			final += "\nTitle verified on the watch page."
		} else {
			final += "\nOpened the watch page; title not verified there."
		}
		s.mc583.final = final
		return
	}
	if i := strings.Index(result, "media chain NOT opened: "); i >= 0 {
		reason := result[i+len("media chain NOT opened: "):]
		if j := strings.Index(reason, ";"); j >= 0 {
			reason = reason[:j]
		}
		reason = cleanMediaTitle623(reason)
		if reason == "" {
			reason = "no video result found"
		}
		s.mc583.final = "Could not open a video: " + reason + "."
		return
	}
	if gateDenied {
		s.mc583.final = "No video was opened: the browser action was denied."
		return
	}
	if failed {
		s.mc583.final = "The media chain failed before opening a video; no repeat navigate was attempted."
	}
}

// cleanMediaTitle623 strips control/format runes and caps the
// title. Deliberately no secret redaction: this is the title of
// the video the owner asked to play, delivered back to the owner.
func cleanMediaTitle623(s string) string {
	s = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f || (r >= '\u202a' && r <= '\u202e') ||
			(r >= '\u2066' && r <= '\u2069') {
			return ' '
		}
		return r
	}, s)
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > 200 {
		s = string(r[:200]) + "…"
	}
	return s
}
