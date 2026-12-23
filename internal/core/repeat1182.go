package core

// r1182 repeat-command loop-break (Atlas order 4b409694,
// fix-forward; r1181 song FAIL: shell_exec `yt-dlp --version`
// succeeded identically x5 and only the 62490-token budget
// stop ended the turn).
//
// Root cause: the identical-failure guard (P2, toolbudget.go)
// counts failures only, and the identical-success dedup
// (round 221) covers dedupableTools only — shell_exec/code_exec
// are explicitly excluded there (side effects / live state).
// recordOutcome recorded no streak for a non-dedupable
// success, so an identical successful command could repeat
// unbounded, each step re-sending the whole prompt.
//
// Guard: identical successes (same folded tool name +
// canonical arguments, identical result) of an eligible tool.
// Two executions are allowed — the first plus one verification
// repeat, mirroring the P2 arm-at-2 and r310 twice-then-stub
// thresholds. The third identical request is not executed: a
// steering stub (deduped bookkeeping, not a failure) tells the
// model the result is unchanged and to change approach or
// answer. A further unchanged request trips the typed
// FailLoopError (steer-then-stop, the r290/r310/r400 pattern).
//
// r1219 (song1218: identical ls+file verify x2, third with
// the same command plus "timeout_seconds":120 executed, then
// the 57645-token budget stop): the key covered ALL canonical
// arguments, so the execution-only timeout field missed the
// armed count. repeatSuccessKey1182 strips timeout_seconds
// for shell_exec/code_exec — it bounds how long the call may
// run, not what it does or what an identical success means.
// The identical-failure guard keeps the full failKey:
// retrying with a longer timeout after timeout failures is
// a legitimate change, so only this success key narrows.
//
// r1195 (song1194: identical yt-dlp exit 0 x3, stub on the
// 4th, executed again on the 5th, 63739-token budget stop):
// the r1182 single consecutive-streak slot was replaced or
// cleared by any intervening outcome, so A,A,other,A,A evaded
// it. Counts are now task-scoped per key — intervening calls,
// failures and notices do not reset them. Legitimate patterns
// stay open: a repeat whose result differs is visible state
// change and restarts that key at one; polling/cheap tools
// and tools with their own loop guards are exempt (below).
// Deterministic safety/budget only — no language intent.

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/irfan/orion/internal/permissions"
	"github.com/irfan/orion/internal/tools"
)

// repeatSuccessExempt1182 are tools whose identical repeat is
// legitimate polling/cheap compute, or that already carry a
// dedicated loop guard / activation semantics: calculator,
// datetime and process_list (the round-221 polling carve-out),
// subagent/task/cron list+get polling, screenshot/ground
// (r290), browser/input (r310/r400), skill/tool_search
// (agent-loop activation/reveal state, and tool_search is
// dedupable anyway).
var repeatSuccessExempt1182 = map[string]bool{
	"calculator":      true,
	"datetime":        true,
	"process_list":    true,
	"subagent_list":   true,
	"subagent_result": true,
	"task_get":        true,
	"task_list":       true,
	"cron_list":       true,
	"screenshot":      true,
	"ground":          true,
	"browser":         true,
	"input":           true,
	"skill":           true,
	"tool_search":     true,
}

// repeatSuccessEligible1182 reports whether the guard covers
// this tool: not dedupable (round 221 already stubs its
// second identical success) and not exempt above.
func repeatSuccessEligible1182(name string) bool {
	folded := permissions.NormalizeToolName(name)
	return !dedupableTools[folded] && !repeatSuccessExempt1182[folded]
}

// repeatSuccessState1182 is one key's task-scoped identical-
// success count (r1195): its identical-result hash, how many
// times it executed this task with that result, and whether
// the steering stub has already been served for it.
type repeatSuccessState1182 struct {
	result  string // sha256 hex of the result text
	count   int
	stubbed bool
}

// maxIdenticalSuccesses1182 is how many identical successes
// execute before the stub: first + one repeat.
const maxIdenticalSuccesses1182 = 2

// repeatSuccessKey1182 is the guard's identity for a call:
// failKey, except shell_exec/code_exec drop the
// execution-only timeout_seconds field first (r1219 above).
// Unparseable arguments keep the plain failKey.
func repeatSuccessKey1182(toolName, arguments string) string {
	folded := permissions.NormalizeToolName(toolName)
	if folded != "shell_exec" && folded != "code_exec" {
		return failKey(toolName, arguments)
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(strings.TrimSpace(arguments)), &m); err != nil {
		return failKey(toolName, arguments)
	}
	if _, ok := m["timeout_seconds"]; !ok {
		return failKey(toolName, arguments)
	}
	delete(m, "timeout_seconds")
	b, err := json.Marshal(m)
	if err != nil {
		return failKey(toolName, arguments)
	}
	return folded + "\x00" + string(b)
}

// recordRepeatSuccess1182 folds one successful outcome into
// the task-scoped counts. Intervening outcomes (other calls,
// dedupable/exempt successes, failures) never reset a key;
// the same call with a different result is visible state
// change and restarts that key at one.
func (s *toolTurnState) recordRepeatSuccess1182(toolName, arguments, resultText string) {
	if !repeatSuccessEligible1182(toolName) {
		return
	}
	key := repeatSuccessKey1182(toolName, arguments)
	sum := sha256.Sum256([]byte(resultText))
	hash := hex.EncodeToString(sum[:])
	if s.rs1182 == nil {
		s.rs1182 = map[string]*repeatSuccessState1182{}
	}
	if e := s.rs1182[key]; e != nil && e.result == hash && !e.stubbed {
		e.count++
		return
	}
	s.rs1182[key] = &repeatSuccessState1182{result: hash, count: 1}
}

// checkRepeatSuccess1182 decides an identical repeat request:
// stub=true serves the steering stub without executing; a
// non-nil error trips the turn (the stub was already served
// and the model repeated unchanged anyway).
func (s *toolTurnState) checkRepeatSuccess1182(toolName, arguments string) (stub bool, loopErr *FailLoopError) {
	if !repeatSuccessEligible1182(toolName) {
		return false, nil
	}
	e := s.rs1182[repeatSuccessKey1182(toolName, arguments)]
	if e == nil || e.count < maxIdenticalSuccesses1182 {
		return false, nil
	}
	if !e.stubbed {
		e.stubbed = true
		return true, nil
	}
	if s.tripped == nil {
		s.tripped = &FailLoopError{
			Tool:              tools.BoundEchoedName(permissions.NormalizeToolName(toolName)),
			Attempts:          e.count,
			RepeatSuccess1182: true,
		}
	}
	return false, s.tripped
}

// repeatSuccessStubResult1182 is the steering stub for the
// third identical request. Generic deterministic English, a
// single conclude-now directive (conclude1210; song1209:
// download succeeded, then the identical read-only verify
// repeated at steps 2/4/5/6 and the turn ended as a loop
// error instead of a success answer — the old menu steer
// offered "take the next action it enables ... or answer",
// and the model kept choosing another call). The evidence
// is already in history unchanged, so the model must give
// its final answer now from that evidence and make no
// further tool calls; the only escape is evidence showing
// the task actually failed or is incomplete, in which case
// a different call (never this one unchanged) is allowed.
func repeatSuccessStubResult1182(toolName string) string {
	return fmt.Sprintf("[%s already ran %d times this turn with identical arguments and the result was unchanged both times; it was not run again. The task evidence is already gathered and verified unchanged: give your final answer now, reporting the outcome from the evidence already gathered, and make no further tool calls. Only if that evidence shows the task failed or is still incomplete may you make a different call instead. Do not repeat this call unchanged.]",
		tools.BoundEchoedName(permissions.NormalizeToolName(toolName)), maxIdenticalSuccesses1182)
}
