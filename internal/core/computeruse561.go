package core

// r561 Lane A: Atlas pivot 4b193ee7 priority 2 (general task
// planning: few steps, right tool first) — Irfan's real Telegram
// task burned tool_search x3 + skill invoke x2 + shell probes
// (which firefox/chromium, launch chromium via shell failed)
// before any desktop action, then /stop.
//
// Root cause (claim 8f070792): browser (r379) and screenshot
// (r549) got intent pre-reveal, but input/ground/launch — the
// general desktop path — stayed deferred. A desktop/app task
// therefore starts with those definitions hidden and only
// shell_exec/skill/tool_search visible, so the first steps are
// discovery and shell detours by construction.
//
// Fix, same pattern as r379/r549: on a desktop/computer-use
// intent turn, pre-reveal input+ground+launch before step 1 and
// ride a first-action steer naming the detours to skip. The
// steer rides only when the browser (r379) steer does not
// already ride (F18 removed the screenshot word-steer) — those
// turns still get
// the bundle revealed as the fallback path, without a second,
// potentially conflicting steer. Non-desktop turns are
// byte-identical: no reveal, no steer.

import "strings"

// computerUseIntent561 reports whether input asks to drive the
// owner's desktop (open an app, click/type/scroll in a window),
// as opposed to answering, searching the web, or acting on
// files/code. Narrow on purpose: a false positive costs three
// tool definitions plus the steer on that turn; a false negative
// keeps today's tool_search path, which still works.
func computerUseIntent561(input string) bool {
	s := strings.ToLower(input)
	if containsAny379(s,
		"computer use", "desktop e", "desktop-e", "on my desktop",
		"on the desktop", "laptop e", "laptop-e", "amar laptop",
		"screen e click", "screen-e click", "window ta",
		"app ta kholo", "app kholo", "application kholo",
		"ডেস্কটপ", "ল্যাপটপে", "স্ক্রিনে ক্লিক", "অ্যাপ খুল", "উইন্ডো") {
		return true
	}
	ctx := containsAny379(s, " app ", " app,", "app ta", "apps",
		"window", "screen", "desktop", "laptop",
		"firefox", "chromium", "chrome")
	if !ctx {
		return false
	}
	return containsAny379(s, "click", "type", "open", "kholo",
		"launch", "press", "scroll", "ক্লিক", "টাইপ", "খুল")
}

// computerUseFirstActionSteer561 rides after the history on a
// desktop-intent turn only (r379 pattern). It names the exact
// first moves and the detours that burned Irfan's 22:54 steps.
const computerUseFirstActionSteer561 = "Desktop task: the input, ground and launch tools are already available — do not tool_search for them, do not invoke a skill for this, and do not probe or start programs with shell_exec (no which firefox/chromium, no launching apps from the shell). Make your first tool call the desktop action itself: launch to open an app or URL, ground to see the window's elements, then input snapshot click/set_text/type/key on what ground showed. Verify the result with ground or screenshot before answering."

// preRevealComputerUse561 reveals input+ground+launch for this
// session when the turn is a desktop task and the tools are
// registered and skill-allowed, so step 1 already offers them.
// Returns true when at least one tool was revealed (the steer
// may ride, subject to the r379 steer in agent.go).
func (a *Agent) preRevealComputerUse561(input string) bool {
	if !computerUseIntent561(input) {
		return false
	}
	var names []string
	for _, name := range []string{"input", "ground", "launch"} {
		if _, ok := a.tools.Get(name); !ok {
			continue
		}
		if allowed, _ := a.skillAllows(name); !allowed {
			continue
		}
		names = append(names, name)
	}
	if len(names) == 0 {
		return false
	}
	a.revealTools(names)
	return true
}
