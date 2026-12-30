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
// The identical-failure guard keeps the timeout value in
// its key: retrying with a longer timeout after timeout
// failures is a legitimate change, so only this success
// key drops it (r1247 below folds its key case there).
//
// r1226 (Vega repeat1219 residual 2, probe-proven): the
// r1219 strip matched only the exact "timeout_seconds"
// key, but Go struct unmarshal matches JSON keys
// case-insensitively and ignores unknown fields (no
// DisallowUnknownFields on tool args), so
// "Timeout_Seconds", "Command" and junk fields all varied
// the key while the tool executed the identical call. The
// key now covers only the schema-known semantic fields,
// matched case-insensitively under their canonical names:
// command (shell_exec), language/code/stdin (code_exec).
// Timeout in any case and unknown fields cannot evade it;
// stdin stays semantic.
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
//
// r1247: the identical-failure guard kept the plain
// failKey, so the r1226 case/junk evasion still worked on
// the failure side — {"Command":X,"junk":1} or
// "Timeout_Seconds" for "timeout_seconds" executed the
// identical failing call under a fresh key and never armed
// the guard. failKey now canonicalizes shell_exec/code_exec
// the same way, except the timeout value stays in the key
// (r1219 rationale above); only its key case is folded and
// junk fields drop.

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
// legitimate polling/live-state, or that already carry a
// dedicated loop guard / activation semantics: datetime and
// process_list (the round-221 polling carve-out; calculator is
// dedupable since the ceiling-partial fix, so the eligible
// check below already excludes it),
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

// repeatSemanticFields1226 are the schema-known fields
// that decide what a shell_exec/code_exec call does (tool
// structs shellExecArgs/codeExecArgs), excluding the
// execution-only timeout_seconds in any case (r1219/r1226
// above). Unknown fields are ignored by the tool structs,
// so they are ignored here too.
var repeatSemanticFields1226 = map[string][]string{
	"shell_exec": {"command"},
	"code_exec":  {"language", "code", "stdin"},
}

// dedupSemanticFields1246 are the schema-known fields of the
// round-221 dedupable tools (arg structs filePathArgs/
// fileReadArgs/globArgs/grepArgs/tool_search query/
// webSearchArgs/webFetchArgs/calculatorArgs). Every field
// changes what the call returns, so all are semantic; field-name case variants
// and unknown fields are not (r1246: checkDedup keyed on the
// case-sensitive canonical arguments, so {"Path":"/x"} or a
// junk field re-executed the identical read past the stub —
// the r1226/r1235 class, left open for dedupable tools).
// Values are never folded: a path differing only by case is
// a different call.
var dedupSemanticFields1246 = map[string][]string{
	"file_list":   {"path"},
	"file_read":   {"path", "start_line", "end_line"},
	"glob":        {"pattern", "path", "max_results"},
	"grep":        {"pattern", "path", "include", "exclude", "literal", "case_insensitive", "context_lines", "max_matches"},
	"tool_search": {"query"},
	"web_search":  {"query", "count"},
	"web_fetch":   {"url", "max_bytes", "fetch_id", "offset"},
	"calculator":  {"expression"},
}

// dedupKey1246 is the round-221 dedup identity: the semantic
// key below for dedupable tools, plain failKey otherwise.
func dedupKey1246(toolName, arguments string) string {
	folded := permissions.NormalizeToolName(toolName)
	fields, ok := dedupSemanticFields1246[folded]
	if !ok {
		return failKey(toolName, arguments)
	}
	if folded == "calculator" && !hasTopLevelFieldFold(arguments, "expression") {
		// No expression: not a valid calculator call (it fails
		// invalid_args and never arms dedup), and keying it on
		// the empty semantic set would collapse distinct
		// malformed calls into one identity. Plain failKey.
		return failKey(toolName, arguments)
	}
	if key, ok := semanticCallKey1246(folded, arguments, fields); ok {
		return key
	}
	return failKey(toolName, arguments)
}

// hasTopLevelFieldFold reports whether arguments is a JSON
// object carrying field (any case) at the top level.
func hasTopLevelFieldFold(arguments, field string) bool {
	var obj map[string]json.RawMessage
	if err := json.Unmarshal([]byte(arguments), &obj); err != nil {
		return false
	}
	for k := range obj {
		if strings.EqualFold(k, field) {
			return true
		}
	}
	return false
}

// waveKey1246 is the intra-wave identical-call identity
// (parallel_tools.go): whichever guard will decide the
// sibling repeat after the first outcome records — dedup
// stub or repeat-success stub — its key must also split the
// wave, or a field-case variant executes concurrently before
// either guard can see it.
func waveKey1246(toolName, arguments string) string {
	if dedupableTool(toolName) {
		return dedupKey1246(toolName, arguments)
	}
	if repeatSuccessEligible1182(toolName) {
		return repeatSuccessKey1182(toolName, arguments)
	}
	return failKey(toolName, arguments)
}

// repeatSuccessKey1182 is the guard's identity for a call:
// failKey, except shell_exec/code_exec key only on their
// semantic fields above, matched case-insensitively (Go
// struct unmarshal honours "Command" exactly as
// "command"). Unparseable or non-object arguments keep
// the plain failKey.
//
// r1235 (Vega repeat1226 residual 1, probe-proven): when
// several case variants of one field are present, struct
// unmarshal executes the LAST variant in JSON order, but a
// map unmarshal loses that order — keying on the exact
// canonical key or the sorted-first variant named a command
// that never ran (wrongful stub one way, evasion the other).
// The object is therefore walked in JSON order and each
// variant overwrites the field, last wins, exactly as the
// tool's unmarshal resolves it.
func repeatSuccessKey1182(toolName, arguments string) string {
	if key, ok := semanticCallKey1247(toolName, arguments, false); ok {
		return key
	}
	return failKey(toolName, arguments)
}

// semanticCallKey1247: shell_exec/code_exec semantic key;
// includeTimeout keeps timeout value (failure guard).
func semanticCallKey1247(toolName, arguments string, includeTimeout bool) (string, bool) {
	folded := permissions.NormalizeToolName(toolName)
	fields, ok := repeatSemanticFields1226[folded]
	if !ok {
		return "", false
	}
	if includeTimeout {
		fields = append(append([]string{}, fields...), "timeout_seconds")
	}
	return semanticCallKey1246(folded, arguments, fields)
}

// semanticCallKey1246 keys a call on its schema-known fields
// only, walked in JSON order with last-variant-wins (r1235).
func semanticCallKey1246(folded, arguments string, fields []string) (string, bool) {
	dec := json.NewDecoder(strings.NewReader(strings.TrimSpace(arguments)))
	// F32: exact numbers, aligned with CanonicalToolArguments —
	// a big numeric field (start_line, timeout_seconds, …)
	// must not float64-round into its neighbour's key.
	dec.UseNumber()
	tok, err := dec.Token()
	if err != nil {
		return "", false
	}
	if d, ok := tok.(json.Delim); !ok || d != '{' {
		return "", false
	}
	semantic := make(map[string]any, len(fields))
	for dec.More() {
		ktok, err := dec.Token()
		if err != nil {
			return "", false
		}
		key, ok := ktok.(string)
		if !ok {
			return "", false
		}
		var v any
		if err := dec.Decode(&v); err != nil {
			return "", false
		}
		for _, field := range fields {
			if strings.EqualFold(key, field) {
				semantic[field] = normalizeJSONNumbersF32(v)
				break
			}
		}
	}
	if _, err := dec.Token(); err != nil { // closing '}'
		return "", false
	}
	if dec.More() { // trailing data after the object
		return "", false
	}
	b, err := json.Marshal(semantic)
	if err != nil {
		return "", false
	}
	return folded + "\x00" + string(b), true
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
