package core

// Round 379 Lane A: step waste before the first browser action
// (Atlas d1fb99ee: real CLI duckduckgo type+click task burned 7
// steps / 68,019 tokens, ceiling hit, navigate/type/click/title
// NONE done).
//
// Root cause (claim note 2026-12-18-0552, staging bfff4385):
// browser is a DEFERRED tool and a fresh CLI process starts with
// an empty revealed set, so step 1 cannot call browser at all —
// the definition is not offered. The system prompt's hidden-tool
// examples do not name browser, tool_search word-matching
// returns REVEALED: none for queries like "duckduckgo" (the word
// is in neither the tool name nor its description), and the core
// web_search/web_fetch/shell_exec tools offered on step 1 tempt
// detours. Every wasted step re-sends the full prompt floor
// (~9-10k tokens), so a handful of discovery/detour steps hits
// the ceiling before any browser action runs.
//
// Fix, agent/tool-reveal layer only (Lane B owns click+type
// chaining inside the browser tool): on a browser-intent turn,
// pre-reveal browser before step 1 and add a one-line
// first-action steer after the history (cache-prefix safe, like
// recall). First browser action can then land at step 1.
// Non-browser turns are byte-identical: no reveal, no steer.

import "strings"

// browserIntent379 reports whether input asks to drive a web
// page (open/navigate/type/click in a browser), as opposed to
// answering from search or acting on local files/apps. Narrow
// on purpose: a false positive costs one tool definition plus
// the steer on that turn; a false negative keeps today's
// tool_search path, which still works.
func browserIntent379(input string) bool {
	s := strings.ToLower(input)
	// Explicit browser/site words.
	for _, w := range []string{"browser", "firefox", "chromium", "ব্রাউজার", "ওয়েবসাইট"} {
		if strings.Contains(s, w) {
			return true
		}
	}
	webCtx := containsAny379(s, "website", "web site", "webpage", "web page",
		"search box", "url", "http://", "https://", "www.",
		".com", ".org", ".net", ".io", ".bd", "duckduckgo", "google", "youtube")
	if !webCtx {
		return false
	}
	return containsAny379(s, "open", "navigate", "visit", "go to", "type",
		"click", "snapshot", "scroll", "kholo", "ক্লিক", "টাইপ", "খুল")
}

func containsAny379(s string, words ...string) bool {
	for _, w := range words {
		if strings.Contains(s, w) {
			return true
		}
	}
	return false
}

// browserFirstActionSteer379 rides after the history on a
// browser-intent turn only. It names the exact first move and
// the detours that burned the d1fb99ee steps.
const browserFirstActionSteer379 = "Browser task: the browser tool is already available — do not tool_search for it, and do not use web_search, web_fetch or shell_exec first. Make your first tool call the browser action itself (navigate to the site, then snapshot, type and click with expect_origin from the snapshot)."

// preRevealBrowser379 reveals browser for this session when the
// turn is a browser task and the tool is registered, so step 1
// already offers it. Returns true when the steer should ride.
func (a *Agent) preRevealBrowser379(input string) bool {
	if !browserIntent379(input) {
		return false
	}
	if _, ok := a.tools.Get("browser"); !ok {
		return false
	}
	if allowed, _ := a.skillAllows("browser"); !allowed {
		return false
	}
	a.revealTools([]string{"browser"})
	return true
}
