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
// Guard: consecutive identical successes (same folded tool
// name + canonical arguments, identical result, no intervening
// recorded outcome) of an eligible tool. Two executions are
// allowed — the first plus one verification repeat, mirroring
// the P2 arm-at-2 and r310 twice-then-stub thresholds. The
// third identical request is not executed: a steering stub
// (deduped bookkeeping, not a failure) tells the model the
// result is unchanged and to change approach or answer. A
// further unchanged request trips the typed FailLoopError
// (steer-then-stop, the r290/r310/r400 pattern).
//
// Legitimate patterns stay open: any intervening recorded
// outcome (a write, a different command, a failure) resets
// the streak, so retry-after-state-change executes; a repeat
// whose result differs is visible state change and resets to
// a streak of one; polling/cheap tools and tools with their
// own loop guards are exempt (below). Deterministic
// safety/budget only — no language or phrasing intent.

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"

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

// repeatSuccessState1182 is the consecutive identical-success
// streak: one key, its identical-result hash, how many times
// it executed consecutively, and whether the steering stub
// has already been served for this streak.
type repeatSuccessState1182 struct {
	key     string
	result  string // sha256 hex of the result text
	count   int
	stubbed bool
}

// maxIdenticalSuccesses1182 is how many consecutive identical
// successes execute before the stub: first + one repeat.
const maxIdenticalSuccesses1182 = 2

// recordRepeatSuccess1182 folds one successful outcome into
// the streak. A different call (including a dedupable or
// exempt success — the world may have changed) resets it; the
// same call with a different result restarts it at one.
func (s *toolTurnState) recordRepeatSuccess1182(toolName, arguments, resultText string) {
	if !repeatSuccessEligible1182(toolName) {
		s.rs1182 = repeatSuccessState1182{}
		return
	}
	key := failKey(toolName, arguments)
	sum := sha256.Sum256([]byte(resultText))
	hash := hex.EncodeToString(sum[:])
	if s.rs1182.key == key && s.rs1182.result == hash && !s.rs1182.stubbed {
		s.rs1182.count++
		return
	}
	s.rs1182 = repeatSuccessState1182{key: key, result: hash, count: 1}
}

// checkRepeatSuccess1182 decides an identical repeat request:
// stub=true serves the steering stub without executing; a
// non-nil error trips the turn (the stub was already served
// and the model repeated unchanged anyway).
func (s *toolTurnState) checkRepeatSuccess1182(toolName, arguments string) (stub bool, loopErr *FailLoopError) {
	if !repeatSuccessEligible1182(toolName) {
		return false, nil
	}
	if s.rs1182.count < maxIdenticalSuccesses1182 || s.rs1182.key != failKey(toolName, arguments) {
		return false, nil
	}
	if !s.rs1182.stubbed {
		s.rs1182.stubbed = true
		return true, nil
	}
	if s.tripped == nil {
		s.tripped = &FailLoopError{
			Tool:              tools.BoundEchoedName(permissions.NormalizeToolName(toolName)),
			Attempts:          s.rs1182.count,
			RepeatSuccess1182: true,
		}
	}
	return false, s.tripped
}

// repeatSuccessStubResult1182 is the steering stub for the
// third identical request. Generic deterministic English: the
// result is already in history unchanged; act on it, change
// the call, wait inside one command if polling external
// state, or answer.
func repeatSuccessStubResult1182(toolName string) string {
	return fmt.Sprintf("[%s already ran %d times this turn with identical arguments and the result was unchanged both times; it was not run again. Use that result now: take the next action it enables, change the arguments or approach if you need something different, or answer. If you are waiting for external state to change, wait inside a single command instead of repeating this call. Do not repeat this call unchanged.]",
		tools.BoundEchoedName(permissions.NormalizeToolName(toolName)), maxIdenticalSuccesses1182)
}
