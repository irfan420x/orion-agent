package core

// r585 Lane A winclose585: window/app close + minimize
// planning gap (claim ed39c285). "window ta bondho koro" /
// "calculator bondho koro" / "app ta minimize koro" fell
// through every pre-reveal intent at main a69515d3:
//   - applaunch582: explicitly excludes bondho/close.
//   - computerUseIntent561: verbs click/type/open/kholo/
//     launch/press/scroll — no close/minimize.
//   - browser379 / mediaplay580 / shot549: navigate, play
//     and screenshot only.
// ground+input are deferred, so step 1 offered neither and
// the first steps were tool_search/skill/shell detours — a
// shell close risks kill/pkill of the wrong process. The
// safe path already exists: ground identifies the window
// and its close/minimize button, input snapshot-clicks it.
// alt+f4 stays denied by input_chord.go design.
//
// Fix, same pattern as r379/r549/r561/r580/r582: a pure
// window-close intent core (strings/regexp only —
// Windows-ready, no OS layer) plus thin wiring in agent.go.
// A close/minimize turn pre-reveals ground+input before
// step 1 and rides ONE first-action steer. Media nouns are
// excluded so mediacontrol581 keeps owning media
// bondho/pause when promoted (guard union hunk-level,
// never whole-file); how-to and launch asks keep today's
// path. Non-close turns are byte-identical: no reveal, no
// steer.

import (
	"regexp"
	"strings"
)

// Latin nouns/verbs match on word boundaries so prose like
// "closed" or "windowsill" never arms on a substring;
// Bengali forms match as substrings.
var (
	winCloseNoun585 = regexp.MustCompile(`\b(?:window|app|application|calculator|terminal|settings|files|file manager|notepad|text editor|vs code|vscode|calendar|clock|photos|camera|browser|firefox|chromium|chrome)\b`)
	winCloseVerb585 = regexp.MustCompile(`\b(?:bondho|close|minimi[sz]e)\b`)
	// r890 dlclose890: Downloads-folder close/minimize
	// ("downloads folder ta bondho koro", "close the
	// downloads folder") armed nothing at main 7808bc0e —
	// the blanket "download" exclusion below killed it and
	// the noun set has no downloads/folder, while dlopen865
	// excludes close/bondho. The folder/window qualifier is
	// required so a transfer stop ("download ta bondho
	// koro", "close the download") keeps today's path.
	dlCloseNoun890 = regexp.MustCompile(`\bdownloads?\s+(?:folder|window)\b`)
	dlCloseNeg890  = regexp.MustCompile(`\b(?:don't|do not|dont|never)\s+(?:\w+\s+){0,6}?(?:close|minimi[sz]e|bondho)\b|\b(?:bondho|close|minimi[sz]e)\s+(?:koro|koris|korish|korio)\s+na\b`)
	// r897 folderclose897: folder896 residual — documents/
	// pictures/home folder close+minimize ("documents
	// folder ta bondho koro", "minimize the home folder")
	// armed nothing at main e2e96d12: the noun set above
	// has no standard-folder noun and r890 added only the
	// downloads qualifier, while dlopen865 excludes
	// close/bondho. Same qualifier rule as r890: folder/
	// window required, so bare "documents bondho", page
	// asks and google-docs stay unarmed; music/videos
	// folders stay out (media guard owns those nouns).
	stdCloseNoun897 = regexp.MustCompile(`\b(?:documents?|pictures?|home)\s+(?:folder|window)\b`)
)

// winCloseIntent585 reports whether input asks to close or
// minimize a named window/app, as opposed to stopping media
// playback, asking how, or launching. Narrow on purpose: a
// false positive costs two tool definitions plus the steer;
// a false negative keeps today's tool_search path.
func winCloseIntent585(input string) bool {
	s := strings.ToLower(input)
	dlFolder := dlCloseNoun890.MatchString(s) ||
		(containsAny379(s, "ডাউনলোডস", "ডাউনলোড ফোল্ডার") &&
			containsAny379(s, "ফোল্ডার", "উইন্ডো"))
	stdFolder := stdCloseNoun897.MatchString(s) ||
		(containsAny379(s, "ডকুমেন্ট", "পিকচার্স", "হোম ফোল্ডার") &&
			containsAny379(s, "ফোল্ডার", "উইন্ডো"))
	if stdFolder && strings.Contains(s, "google") {
		return false
	}
	if (dlFolder || stdFolder) && (dlCloseNeg890.MatchString(strings.ReplaceAll(s, "’", "'")) ||
		containsAny379(s, "বন্ধ করো না", "বন্ধ করিস না")) {
		return false
	}
	if containsAny379(s, "how", "kivabe", "ki bhabe", "কীভাবে",
		"install", "uninstall",
		"gan", "song", "music", "video", "youtube",
		"গান", "ভিডিও", "pause", "chalao", "kholo", "খোলো") ||
		(strings.Contains(s, "download") && !dlFolder) {
		return false
	}
	verb := winCloseVerb585.MatchString(s) ||
		containsAny379(s, "বন্ধ কর", "বন্ধ করে")
	if !verb {
		return false
	}
	return dlFolder || stdFolder || winCloseNoun585.MatchString(s) ||
		containsAny379(s, "উইন্ডো", "অ্যাপ", "ক্যালকুলেটর",
			"টার্মিনাল", "সেটিংস", "নোটপ্যাড", "ক্যালেন্ডার",
			"ক্যামেরা")
}

// winCloseFirstActionSteer585 rides after the history on a
// window close/minimize turn only. It names the exact first
// moves (ground, then snapshot-click the grounded button)
// and the unsafe detours to skip.
const winCloseFirstActionSteer585 = "Window close task: the ground and input tools are already available — do not tool_search for them, do not invoke a skill for this, and do not close anything with shell_exec (no kill/pkill) or alt+f4. Make your first tool call ground to identify the named window and its close or minimize button element, then input snapshot click that grounded element, then ground again to verify the window closed or minimized. If ground shows no such button, say so instead of guessing a coordinate. Report only what ground showed."

// preRevealWinClose585 reveals ground+input for this session
// when the turn is a window close/minimize task and the
// tools are registered and skill-allowed, so step 1 already
// offers them. Returns true when at least one tool was
// revealed (the steer may ride, subject to the steers above
// it in agent.go).
func (a *Agent) preRevealWinClose585(input string) bool {
	if !winCloseIntent585(input) {
		return false
	}
	var names []string
	for _, name := range []string{"ground", "input"} {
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
