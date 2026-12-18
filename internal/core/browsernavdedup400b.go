package core

// r400 lane B navdedup400b: dedup repeat plain navigate (Atlas
// 4c621087 live-fail: reserve396 deployed main 3ec05db7, model
// navigated twice plain instead of ONE chain navigate+type+click,
// reserve forced final, provider 400, type/click/title NOT done,
// 14125 tokens).
//
// Root cause: the browser tool description already steers the
// one-call chain (browser.go ONE-CALL ACT, DDG example) but
// nothing enforces it. Browser is not dedupable (side effects,
// toolbudget.go) and the r310 repeat guard arms only on
// non-progress verdicts, so an identical plain navigate — a
// progress success — re-executes. That second simple step spends
// the r396 chain continuation, simpleBrowserSteps reaches 2, and
// reserve-final strips tools before type/click can execute and
// latch the flow complex.
//
// Guard: an identical PLAIN navigate (action=navigate, no
// selector/value/text chain fields, same URL) that already
// succeeded this turn with no intervening success is refused in
// the decision phase — before the gate (no repeat approval card)
// and execution (no re-navigation) — with a steering stub
// demanding the one-call chain or a type/click on the open page.
// A further identical request trips FailLoopError{NavRepeat},
// mirroring r290/r310. The stub batch is not charged as a simple
// step and exactly one recovery continuation is re-granted at
// the reserve (agent.go), bounded once, so the wasted repeat
// does not kill the click/type task; then reserve-final governs
// as before. Chain navigates, different URLs, and repeats after
// an intervening success (observation or progress) execute
// untouched.
//
// Security: only the SHA-256 of the normalised URL is retained,
// the stub echoes no URL or argument text, and no new input
// sink, exec, or network path is added.

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"

	"github.com/irfan/orion/internal/permissions"
	"github.com/irfan/orion/internal/tools"
)

// navDedupState is the per-turn repeat-plain-navigate state,
// embedded in toolTurnState and only touched from the run loop's
// sequential phases.
type navDedupState struct {
	key     string // hash of the armed plain-navigate URL; "" = disarmed
	stubbed bool   // steering stub already given for this arm
}

// plainNavigateKey400b returns the dedup key for a plain navigate
// call, or "" for anything else: non-browser tools, non-navigate
// actions, chain navigates carrying selector/value/text, missing
// URL, or malformed arguments (unknown executes, never stubbed).
func plainNavigateKey400b(toolName, arguments string) string {
	if permissions.NormalizeToolName(toolName) != "browser" {
		return ""
	}
	var parsed struct {
		Action   string `json:"action"`
		URL      string `json:"url"`
		Selector string `json:"selector"`
		Value    string `json:"value"`
		Text     string `json:"text"`
	}
	if err := json.Unmarshal([]byte(arguments), &parsed); err != nil {
		return ""
	}
	if strings.ToLower(strings.TrimSpace(parsed.Action)) != "navigate" ||
		strings.TrimSpace(parsed.Selector) != "" ||
		strings.TrimSpace(parsed.Value) != "" ||
		strings.TrimSpace(parsed.Text) != "" {
		return ""
	}
	url := strings.TrimSpace(parsed.URL)
	if url == "" {
		return ""
	}
	// duckduckgo.com and duckduckgo.com/ are the same repeat.
	url = strings.TrimSuffix(url, "/")
	sum := sha256.Sum256([]byte(url))
	return hex.EncodeToString(sum[:])
}

// recordNavDedupSuccess400b folds one successful call into the
// guard, from recordOutcome's success branch. A plain navigate
// arms it; any other success is intervening observation/progress
// and resets it (snapshot-then-reload stays legitimate).
func (s *toolTurnState) recordNavDedupSuccess400b(toolName, arguments string) {
	if key := plainNavigateKey400b(toolName, arguments); key != "" {
		s.nd = navDedupState{key: key}
		return
	}
	s.nd = navDedupState{}
}

// checkNavDedup400b decides one call in the decision phase,
// before the gate and execution. stub=true answers with
// navDedupStubResult400b without executing; a non-nil error is
// the tripped guard. Only the armed identical plain navigate is
// decided here.
func (s *toolTurnState) checkNavDedup400b(toolName, arguments string) (stub bool, loopErr *FailLoopError) {
	key := plainNavigateKey400b(toolName, arguments)
	if key == "" || s.nd.key != key {
		return false, nil
	}
	if !s.nd.stubbed {
		s.nd.stubbed = true
		return true, nil
	}
	if s.tripped == nil {
		s.tripped = &FailLoopError{
			Tool:      tools.BoundEchoedName(permissions.NormalizeToolName(toolName)),
			Attempts:  2,
			LastError: "identical plain navigate repeated after the dedup steering stub",
			NavRepeat: true,
		}
	}
	return false, s.tripped
}

// navDedupStubResult400b steers tool choice: the page is already
// open, so the remaining act must chain in ONE call or act on
// the open page — re-navigating plain only burns the budget.
func navDedupStubResult400b() string {
	return "[repeat navigate deduped: browser was not executed — you already navigated to this exact URL this turn and that page is open, so navigating again plain is not progress. If the task still needs typing or clicking, chain it all in ONE browser call now — action=navigate with selector+value+text — or type/click on the open page; if the evidence in hand already answers the task, answer now. A further identical plain navigate stops the turn.]"
}
