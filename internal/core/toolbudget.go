package core

// P1 tool-result budget + P2 fail-loop guard (prompt/token fix
// plan P1-P6, muse-notes 874bd77).
//
// Root cause these close: the registry caps each result on its
// own (per-tool 8-32 KiB, 256 KiB otherwise), but nothing capped
// the AGGREGATE. One step could append 8 results (~256 KiB,
// ~64k tokens) and every later step re-sent all of them, so the
// prompt grew quadratically across a tool-heavy turn; and a tool
// failing identically was retried step after step, re-sending
// the whole prompt each time, until max_steps.
//
// P1: a per-step and a per-turn aggregate budget over
// model-visible tool-result text, applied at the single append
// seam (executeToolWave finalisation, call order) before the
// result enters history — so it bounds every later provider
// call, not only ingestion. Over-budget text is persisted in
// full under <DataDir>/tool-results/ and the model gets a
// head+tail preview plus the path and how to read more, instead
// of a re-dump. Truncation is the typed
// tools.ToolResult.Truncated flag, never text-sniffed, and the
// bytes kept out of the prompt are counted for the turn log
// (bytes_saved=).
//
// P2: the same tool with the same canonical arguments failing
// twice in a turn arms the guard; a further identical attempt
// is refused without executing (no approval card, no side
// effects) and the turn stops with a typed FailLoopError that
// names the tool and carries the last failure — outcome is
// never ok on that path (the failures already counted as tool
// errors, and Run returns the error). Different arguments are
// a new attempt; a success with identical arguments resets
// the count. The graceful web_fetch budget refusal is not a
// tool error, but it is loopCounted: repeating the identical
// over-budget fetch arms/trips the guard instead of looping
// to max_steps (or resetting an armed count as a success
// would).

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/irfan/orion/internal/filelock"
	"github.com/irfan/orion/internal/permissions"
	"github.com/irfan/orion/internal/tools"
)

// Aggregate budgets at the default per-result cap
// (tools.DefaultMaxToolResultBytes, 256 KiB). They scale with
// the configured cap exactly like the per-tool caps
// (tools.CapForTool): an owner who raised max_tool_result_bytes
// asked for bigger dumps and gets proportionally bigger
// aggregates; a lowered cap tightens them, subject to floors
// that keep a turn usable (a notice-only result is ~200 bytes,
// so the floors still admit real previews).
const (
	toolStepBudgetBytes = 64 * 1024  // ~16k tokens of new tool text per step
	toolTurnBudgetBytes = 192 * 1024 // ~48k tokens of tool text per turn, worst case
	toolStepBudgetFloor = 8 * 1024
	toolTurnBudgetFloor = 16 * 1024
	// minBudgetPreview is the smallest admitted text worth
	// carrying: below it the result is the budget notice alone
	// (path + how to read), still bounded and counted.
	minBudgetPreview = 512
	// Retention for persisted results (P2-4): they are a
	// debugging aid for the current conversation, not an
	// archive. Every persist sweeps our own files older than
	// the age cap and beyond the newest count cap, so the
	// store cannot grow without bound across turns.
	toolResultRetentionAge   = 7 * 24 * time.Hour
	toolResultRetentionCount = 200
)

// toolTurnState is the per-turn P1+P2 state threaded through
// executeToolBatch across steps. It is only touched from the
// run loop's sequential phases (decision and finalisation), so
// it needs no lock.
type toolTurnState struct {
	browserEffectPending bool
	stepBudget           int
	turnBudget           int
	stepUsed             int
	turnUsed             int
	bytesSaved           int
	storeDir             string // <DataDir>/tool-results; "" disables persistence
	logf                 func(format string, args ...any)

	// P2: identical-failure counts keyed by folded tool name +
	// canonical arguments, and the last failure text per key
	// (for the honest stop report). tripped is set when a
	// refused repeat ends the turn.
	failures map[string]int
	lastFail map[string]string
	// successes holds identical read-only bulk calls that already
	// succeeded this turn (round 221 dedup): a repeat is answered
	// with a short stub instead of re-executing and re-appending
	// the full result every later step re-sends. Cleared by any
	// successful non-dedupable call (the world may have changed).
	successes map[string]bool
	// errCounts counts identical normalised error texts across
	// all tools/arguments this turn (same-error stop).
	errCounts map[string]int
	tripped   *FailLoopError
	// obs is the round-290 screenshot/ground no-progress loop state
	// (browserloop290.go).
	obs obsLoopState
	// ff is the round-305 launch+browser fail-fast state
	// (browserfailfast305.go).
	ff desktopFailFastState
	// rv is the round-310 same-action/same-verdict repetition
	// state (browserrepeat310.go).
	rv repeatVerdictState
	// nd is the r400 repeat-plain-navigate dedup state
	// (browsernavdedup400b.go).
	nd navDedupState
	// cf is the armed type/click leg bookkeeping state
	// (browserchainforce404.go).
	cf chainForceState
	// captureDenial18 is the F18 denied-capture anti-bypass
	// state (capturedenial18.go): armed only by a gate-denied
	// screenshot/ground proposal, never by input words.
	captureDenial18 captureDenialState18
	// networkDenial is the network gate-denial terminal guard
	// state (networkdenial.go): armed only by an owner-denied
	// ClassNetwork proposal, never by input words.
	networkDenial     networkDenialState
	invalidBrowser432 int
	// invalidCalls592 is the r592 consecutive invalid-argument
	// call count (invalidcall592.go); any success resets it.
	invalidCalls592 int
	// unknownCalls593 is the r593 consecutive unknown-tool
	// call count (unknowncall593.go); any success resets it.
	unknownCalls593 int
	// invalidArgs594 is the r594 consecutive schema-invalid
	// call count (invalidargs594.go); any non-failed outcome
	// resets it.
	invalidArgs594 int
	// rs1182 is the r1182/r1195 task-scoped identical-success
	// counts by failKey (repeat1182.go).
	rs1182 map[string]*repeatSuccessState1182
	// deniedCalls596 is the r596 consecutive denied call
	// count (deniedcall596.go); any non-failed outcome
	// resets it.
	deniedCalls596 int
}

// FailLoopError stops a turn whose model kept retrying an
// identical failing tool call. It is returned by Run (and
// carried on TurnFinished.Err) so the caller reports it to the
// owner instead of the loop burning further steps.
type FailLoopError struct {
	Tool string
	// Attempts is how many identical attempts failed before
	// the refused repeat (or, for SameError, how many times the
	// identical error occurred).
	Attempts int
	// LastError is the bounded text of the last failure.
	LastError string
	// SameError marks the same-error stop: the identical error
	// text repeated across varying arguments/tools, which the
	// identical-call guard cannot see.
	SameError bool
	// ObservationLoop marks the round-290 no-progress observation
	// stop: repeated screenshot/ground captures with unchanged
	// evidence and no intervening action, refused once with a
	// steering stub and then requested again. Attempts is how many
	// consecutive observation successes preceded the stop.
	ObservationLoop bool
	// DesktopFailFast marks the round-305 stop: launch and browser
	// both failed this turn, observation was refused with a
	// steering stub, and screenshot/ground was requested again.
	// LastError carries both failure reasons.
	DesktopFailFast bool
	// RepeatVerdict marks the round-310 stop: the identical
	// browser/input action returned the identical non-progress
	// verdict twice, was refused once with a steering stub, and
	// was requested again unchanged. Attempts is how many
	// identical action+verdict successes preceded the stop;
	// LastError carries the bounded verdict text.
	RepeatVerdict bool
	// NavRepeat marks the r400 stop: an identical plain navigate
	// was deduped with a steering stub (the page was already
	// open) and requested again unchanged instead of chaining
	// the type/click in one call.
	NavRepeat bool
	// CaptureDenial18 marks the F18 stop: after the owner denied
	// a screenshot/ground proposal, the model attempted its own
	// shell/code screen capture again after the own-capture
	// block stub. Attempts is how many own-capture attempts were
	// refused.
	CaptureDenial18 bool
	// InvalidCall592 marks the r592 stop: consecutive tool
	// calls whose arguments were not a JSON object (never
	// executed) reached the threshold with varying payloads
	// evading the identical-call/same-error guards. Attempts
	// is how many consecutive invalid calls preceded the stop.
	InvalidCall592 bool
	// UnknownCall593 marks the r593 stop: consecutive tool
	// calls naming a tool that does not exist (never executed)
	// reached the threshold with varying invented names
	// evading the identical-call/same-error guards. Attempts
	// is how many consecutive unknown calls preceded the stop.
	UnknownCall593 bool
	// InvalidArgs594 marks the r594 stop: consecutive tool
	// calls with a valid JSON object that failed schema/
	// argument validation (never executed) reached the
	// threshold with varying bad values evading the
	// identical-call/same-error guards. Attempts is how many
	// consecutive invalid-args calls preceded the stop.
	InvalidArgs594 bool
	// DeniedCall596 marks the r596 stop: consecutive tool
	// calls refused by the security denylist / policy
	// (typed ToolError kind "denied", never executed)
	// reached the threshold with varying denied payloads
	// evading the identical-call/same-error guards. Attempts
	// is how many consecutive denied calls preceded the stop.
	DeniedCall596 bool
	// RepeatSuccess1182 marks the r1182 stop: an eligible tool
	// succeeded identically (same canonical arguments, same
	// result, consecutively) maxIdenticalSuccesses1182 times,
	// was refused once with a steering stub, and was requested
	// again unchanged. Attempts is how many identical
	// successes preceded the stop.
	RepeatSuccess1182 bool
	// NetworkGateDenial marks the network gate-denial stop
	// (networkdenial.go): either a network tool's approval could
	// not be requested at all (GateDenialSource prompt-failed,
	// Tool is the denied tool, LastError the gate
	// reason), or a further network tool was requested after the
	// owner declined one (GateDenialSource prompt, Tool is the
	// refused bypass tool, DeniedTool the owner-declined tool).
	NetworkGateDenial bool
	GateDenialSource  string
	DeniedTool        string
}

func (e *FailLoopError) Error() string {
	if e.NetworkGateDenial && e.DeniedTool != "" {
		return fmt.Sprintf("core: stopped a network-denial bypass: tool %q was not executed because the owner declined the network tool call %q this turn — a denial is not routed around with another network tool; report the denial to the owner",
			e.Tool, e.DeniedTool)
	}
	if e.NetworkGateDenial {
		return fmt.Sprintf("core: stopped after an approval-gate denial: tool %q was denied because approval could not be requested (%s) — this is not an owner decline; nobody could be asked this turn, so trying another network tool cannot succeed. Re-run interactively or with --yes to approve gated tools",
			e.Tool, e.LastError)
	}
	if e.DesktopFailFast {
		return fmt.Sprintf("core: stopped by desktop fail-fast: launch and browser both failed this turn and observation was requested again after a no-retry warning (last tool %q); whether the page opened is unknown; failure reasons: %s — report the failure to the owner or change the approach",
			e.Tool, e.LastError)
	}
	if e.RepeatVerdict {
		return fmt.Sprintf("core: stopped a same-verdict action loop: tool %q returned the identical non-progress verdict %d times with identical arguments and was requested again unchanged after a no-repeat warning; last verdict: %s — snapshot to see the current state, change the approach, or ask the owner how to proceed",
			e.Tool, e.Attempts, e.LastError)
	}
	if e.NavRepeat {
		return fmt.Sprintf("core: stopped a repeat-navigate loop: tool %q was asked to navigate plain to the already-open page again after a dedup warning instead of chaining the type/click in one call — act on the open page, change the approach, or ask the owner how to proceed",
			e.Tool)
	}
	if e.CaptureDenial18 {
		return fmt.Sprintf("core: stopped a screenshot own-capture loop: tool %q was asked to capture the screen via shell/code again after the owner denied a capture this turn (%d attempts refused) — do not bypass the denial, report it to the owner",
			e.Tool, e.Attempts)
	}
	if e.ObservationLoop {
		return fmt.Sprintf("core: stopped an observation loop: %d consecutive screenshot/ground captures returned unchanged evidence with no intervening action and observation was requested again after a no-progress warning (last tool %q) — act on the evidence already gathered, change the approach, or ask the owner how to proceed",
			e.Attempts, e.Tool)
	}
	if e.InvalidCall592 {
		return fmt.Sprintf("core: stopped an invalid-call loop: %d consecutive tool calls had arguments that are not a JSON object and never executed (last from tool %q); last failure: %s — send arguments as one JSON object, change the approach, or ask the owner how to proceed",
			e.Attempts, e.Tool, e.LastError)
	}
	if e.UnknownCall593 {
		return fmt.Sprintf("core: stopped an unknown-tool loop: %d consecutive tool calls named a tool that does not exist and never executed (last %q); last failure: %s — use a tool from the catalogue (tool_search reveals more), change the approach, or ask the owner how to proceed",
			e.Attempts, e.Tool, e.LastError)
	}
	if e.InvalidArgs594 {
		return fmt.Sprintf("core: stopped an invalid-args loop: %d consecutive tool calls failed argument validation and never executed (last from tool %q); last failure: %s — fix the argument values to match the tool schema, change the approach, or ask the owner how to proceed",
			e.Attempts, e.Tool, e.LastError)
	}
	if e.DeniedCall596 {
		return fmt.Sprintf("core: stopped a denied-call loop: %d consecutive tool calls were refused by policy and never executed (last from tool %q); last failure: %s — do not retry denied actions with varied payloads, change the approach, or ask the owner how to proceed",
			e.Attempts, e.Tool, e.LastError)
	}
	if e.RepeatSuccess1182 {
		return fmt.Sprintf("core: stopped a repeat-success loop: tool %q succeeded %d times with identical arguments and an unchanged result and was requested again unchanged after a no-repeat warning — use the result already gathered, change the approach, or ask the owner how to proceed",
			e.Tool, e.Attempts)
	}
	if e.SameError {
		return fmt.Sprintf("core: stopped a fail loop: the identical tool error occurred %d times this turn (last from tool %q); last failure: %s — change the approach or ask the owner how to proceed",
			e.Attempts, e.Tool, e.LastError)
	}
	return fmt.Sprintf("core: stopped a fail loop: tool %q failed %d times with identical arguments and was about to be retried unchanged; last failure: %s — change the approach or ask the owner how to proceed",
		e.Tool, e.Attempts, e.LastError)
}

// newToolTurnState sizes the budgets from this agent's own
// per-result cap (per-chat S5: the shared registry default must
// not size one chat's aggregates from another chat's cap).
func (a *Agent) newToolTurnState() *toolTurnState {
	configured := a.toolResultCapBytes()
	scale := func(base, floor int) int {
		scaled := int(int64(base) * int64(configured) / int64(tools.DefaultMaxToolResultBytes))
		if scaled < floor {
			return floor
		}
		return scaled
	}
	s := &toolTurnState{
		stepBudget: scale(toolStepBudgetBytes, toolStepBudgetFloor),
		turnBudget: scale(toolTurnBudgetBytes, toolTurnBudgetFloor),
		failures:   map[string]int{},
		lastFail:   map[string]string{},
		successes:  map[string]bool{},
		errCounts:  map[string]int{},
		logf:       a.logf,
	}
	if a.toolResultDir != "" {
		s.storeDir = a.toolResultDir
	} else if a.cfg != nil && strings.TrimSpace(a.cfg.DataDir) != "" {
		s.storeDir = filepath.Join(a.cfg.DataDir, "tool-results")
	}
	return s
}

// beginStep resets the per-step aggregate; the turn aggregate
// and the fail-loop counts persist across steps.
func (s *toolTurnState) beginStep() { s.stepUsed = 0 }

// admit applies the aggregate budgets to one result about to
// enter history and returns the text the model will see.
// Under-budget text is returned byte-identical. Over-budget
// text is persisted in full (best-effort) and replaced by a
// bounded preview + notice; truncated reports that via the
// typed flag the caller folds into the result. Every admitted
// byte — notice included — counts against both budgets, so
// the bound is on what is actually re-sent.
func (s *toolTurnState) admit(toolName, text string) (admitted string, truncated bool) {
	allowance := s.stepBudget - s.stepUsed
	if turnLeft := s.turnBudget - s.turnUsed; turnLeft < allowance {
		allowance = turnLeft
	}
	if len(text) <= allowance {
		s.stepUsed += len(text)
		s.turnUsed += len(text)
		return text, false
	}
	path, persistErr := s.persist(toolName, text)
	if persistErr != nil && s.logf != nil {
		s.logf("tool %q: persisting over-budget result failed: %v (preview only, full text not saved)", tools.BoundEchoedName(toolName), persistErr)
	}
	notice := budgetNotice(toolName, len(text), path)
	previewBudget := allowance - len(notice)
	if previewBudget < minBudgetPreview {
		// Allowance spent (or nearly): the notice alone is
		// the result. It slightly overruns a spent allowance
		// by design — bounded (~200 bytes), counted below,
		// and the model still learns where the data is.
		admitted = notice
	} else {
		admitted = tools.TruncateToolResult(text, previewBudget) + notice
	}
	s.stepUsed += len(admitted)
	s.turnUsed += len(admitted)
	if saved := len(text) - len(admitted); saved > 0 {
		s.bytesSaved += saved
	}
	return admitted, true
}

// budgetNotice is the model-facing explanation appended to an
// over-budget preview. It never claims a path that was not
// written (path == "" when persistence failed or is disabled).
// The tool name is model-controlled, so it is echoed only
// through tools.BoundEchoedName: an unbounded name in the
// notice would itself break the aggregate bound (P2-1).
func budgetNotice(toolName string, totalBytes int, path string) string {
	name := tools.BoundEchoedName(toolName)
	if path != "" {
		return fmt.Sprintf("\n[tool-result budget: full %s result (%d bytes) saved to %s — read a specific range with file_read or search it with grep instead of re-running the tool or re-reading the whole output]\n",
			name, totalBytes, path)
	}
	return fmt.Sprintf("\n[tool-result budget: %s result (%d bytes) exceeded the per-step/per-turn tool-result budget and was truncated; narrow the request (specific range, tighter search) instead of re-running it whole]\n",
		name, totalBytes)
}

var toolResultSeq atomic.Int64

// sanitiseToolNameForFile maps a model-controlled tool name to
// a plain filename component: lower-case letters, digits, '-' and
// '_' survive, everything else (path separators, dots, controls,
// non-ASCII) becomes '_', bounded to 64 bytes, edge '_'/'-'
// trimmed. A name like "../../evil" therefore persists as plain
// "evil": inside the store, never a traversal (P1-1).
func sanitiseToolNameForFile(toolName string) string {
	name := permissions.NormalizeToolName(toolName)
	var b strings.Builder
	for _, r := range name {
		if b.Len() >= 64 {
			break
		}
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '-', r == '_':
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
	}
	out := strings.Trim(b.String(), "_-")
	if out == "" {
		return "tool"
	}
	return out
}

// persist writes the full result under storeDir (0700 dir,
// 0600 file: tool output can carry anything the tool read).
// The name is timestamp + pid + sequence + sanitised tool, so
// concurrent turns and same-second results never collide.
//
// Containment is defence in depth (P1-1/P2-4): the tool name is
// sanitised to a plain component, the final path is verified to
// sit directly inside storeDir, the store dir itself is refused
// when it is a symlink (never followed), and the file is created
// with O_EXCL through an os.Root anchored at the store, so a
// pre-planted symlink at the target name cannot redirect the
// write either. Any failure is fail-open for the caller: preview
// plus a notice without a path.
func (s *toolTurnState) persist(toolName, text string) (string, error) {
	if s.storeDir == "" {
		return "", nil
	}
	if info, err := os.Lstat(s.storeDir); err == nil {
		if info.Mode()&os.ModeSymlink != 0 {
			return "", fmt.Errorf("tool-result store %q is a symlink; refusing to follow it", s.storeDir)
		}
		if !info.IsDir() {
			return "", fmt.Errorf("tool-result store %q is not a directory", s.storeDir)
		}
	} else if !os.IsNotExist(err) {
		return "", err
	}
	if err := os.MkdirAll(s.storeDir, 0o700); err != nil {
		return "", err
	}
	// Re-check after MkdirAll (the dir may have appeared since
	// the Lstat) and tighten a pre-existing loose directory.
	info, err := os.Lstat(s.storeDir)
	if err != nil {
		return "", err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return "", fmt.Errorf("tool-result store %q is not a plain directory; refusing to write through it", s.storeDir)
	}
	if info.Mode().Perm() != 0o700 {
		// statecap28 r277: fd-bound NOFOLLOW chmod — the Lstat
		// above does not bind the path Chmod, so a symlink
		// swapped in after it redirected the mode change.
		if err := chmodPlainDirNoFollow(s.storeDir, 0o700); err != nil {
			return "", err
		}
	}
	name := fmt.Sprintf("%s-%d-%d-%s.txt",
		time.Now().Format("20060102-150405"), os.Getpid(),
		toolResultSeq.Add(1), sanitiseToolNameForFile(toolName))
	path := filepath.Join(s.storeDir, name)
	if filepath.Dir(path) != filepath.Clean(s.storeDir) {
		return "", fmt.Errorf("persisted result path %q escapes the tool-result store", path)
	}
	root, err := os.OpenRoot(s.storeDir)
	if err != nil {
		return "", err
	}
	defer root.Close()
	f, err := root.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return "", err
	}
	if _, err := f.WriteString(text); err != nil {
		f.Close()
		return "", err
	}
	if err := f.Close(); err != nil {
		return "", err
	}
	s.sweepStore(root)
	return path, nil
}

// isPersistedResultName reports whether name matches the shape
// persist writes (YYYYMMDD-HHMMSS-pid-seq-tool.txt). The
// retention sweep only ever deletes files of this shape, so a
// foreign file in the store dir is never touched.
func isPersistedResultName(name string) bool {
	if !strings.HasSuffix(name, ".txt") || len(name) < len("20060102-150405-1-1-t.txt") {
		return false
	}
	digits := func(s string) bool {
		for _, r := range s {
			if r < '0' || r > '9' {
				return false
			}
		}
		return len(s) > 0
	}
	parts := strings.SplitN(name, "-", 5)
	return len(parts) == 5 && len(parts[0]) == 8 && digits(parts[0]) &&
		len(parts[1]) == 6 && digits(parts[1]) &&
		digits(parts[2]) && digits(parts[3]) && parts[4] != ".txt"
}

// sweepStore enforces the retention policy (P2-4) after a
// persist: our files older than toolResultRetentionAge are
// deleted, and only the newest toolResultRetentionCount remain.
// Best-effort: a sweep failure never fails the persist that
// triggered it, and deletion goes through the anchored root so
// it cannot leave the store.
func (s *toolTurnState) sweepStore(root *os.Root) {
	entries, err := os.ReadDir(s.storeDir)
	if err != nil {
		return
	}
	type candidate struct {
		name string
		mod  time.Time
	}
	var ours []candidate
	cutoff := time.Now().Add(-toolResultRetentionAge)
	for _, e := range entries {
		if e.IsDir() || !isPersistedResultName(e.Name()) {
			continue
		}
		info, err := root.Lstat(e.Name())
		if err != nil {
			continue
		}
		if info.Mode()&os.ModeSymlink != 0 {
			// A symlink wearing our filename shape is never
			// followed; remove the link itself (root.Remove
			// cannot touch its target).
			_ = root.Remove(e.Name())
			continue
		}
		if !info.Mode().IsRegular() {
			continue
		}
		if info.ModTime().Before(cutoff) {
			_ = root.Remove(e.Name())
			continue
		}
		ours = append(ours, candidate{name: e.Name(), mod: info.ModTime()})
	}
	if len(ours) <= toolResultRetentionCount {
		return
	}
	slices.SortFunc(ours, func(a, b candidate) int {
		if c := b.mod.Compare(a.mod); c != 0 {
			return c // newest first
		}
		return strings.Compare(b.name, a.name)
	})
	for _, c := range ours[toolResultRetentionCount:] {
		_ = root.Remove(c.name)
	}
}

// failKey identifies one exact call: folded tool name plus
// canonical arguments (key order and whitespace do not make a
// repeat a different call). shell_exec/code_exec key on
// their schema-known fields instead (r1247, repeat1182.go):
// struct unmarshal honours case variants and ignores junk
// fields, so raw canonical arguments let an identical
// failing call evade the guard by varying either. The
// timeout value stays in this key (a longer timeout after
// timeout failures is a legitimate change, r1219); only
// its key case folds.
func failKey(toolName, arguments string) string {
	if key, ok := semanticCallKey1247(toolName, arguments, true); ok {
		return key
	}
	return permissions.NormalizeToolName(toolName) + "\x00" + CanonicalToolArguments(arguments)
}

// dedupableTools are the read-only tools whose identical repeat
// in one turn carries no new information (round 221: Atlas CLI
// proof, file_list x5 to the 68,801-token ceiling with no
// launch). The set mirrors the capped bulk producers in
// tools/caps.go minus shell_exec/code_exec/browser (side effects
// or live state) and process_list/datetime (live state / polling:
// datetime's answer changes with the clock, so an identical
// repeat can carry new information and a stub would serve stale
// time). Fail-closed: a tool not listed here is never deduped.
//
// r606 searchdedup606 adds tool_search: the registry search is
// stateless and the reveal is monotonic (a revealed tool stays
// offered for the session), so an identical re-search can only
// return what the model already has — yet as a non-dedupable
// success it reset every consecutive-failure breaker and cleared
// this dedup set, so a discovery loop re-searching one keyword
// burned a full prompt resend per step with no guard able to
// trip. Any non-dedupable success (using a revealed tool, ending
// a skill that withheld a match) clears the set, so a legitimate
// re-search after a state change still executes. skill stays
// excluded: an identical load after skill-end must re-activate,
// and the dedup key cannot see activation state.
var dedupableTools = map[string]bool{
	"file_list":   true,
	"file_read":   true,
	"glob":        true,
	"grep":        true,
	"tool_search": true,
	"web_search":  true,
	"web_fetch":   true,
	// Calculator is deterministic: identical expression always
	// the same answer, and it changes no state, so its success
	// arms this set instead of clearing it (a calculator step
	// must not resurrect a deduped tool_search — r606 evasion).
	// Exempting it let calculator 2+3 repeat x4, each repeat a
	// full prompt resend to the ceiling (live 2026-12-29).
	"calculator": true,
}

func dedupableTool(name string) bool {
	return dedupableTools[permissions.NormalizeToolName(name)]
}

// checkDedup reports whether this call is an identical repeat of
// a dedupable call that already succeeded this turn. The caller
// answers with dedupStubResult without executing: not a failure,
// the turn continues, and the stub points the model at the
// result it already has instead of another full copy.
func (s *toolTurnState) checkDedup(toolName, arguments string) bool {
	return dedupableTool(toolName) && s.successes[dedupKey1246(toolName, arguments)]
}

// dedupStubResult is the short model-facing answer for a deduped
// repeat. It must steer tool choice, not just save bytes: use
// the earlier result, change the arguments, or take the next
// action the result enables.
func dedupStubResult(toolName string) string {
	return fmt.Sprintf("[%s already called with identical arguments this turn; its full result is above in this conversation and was not re-fetched. Use that result now: take the next action it enables, change the arguments if you need different data, or answer. Do not repeat this call unchanged.]",
		tools.BoundEchoedName(permissions.NormalizeToolName(toolName)))
}

// maxIdenticalFailures is the P2 threshold from the plan: the
// same call failing twice arms the guard.
const maxIdenticalFailures = 2

// checkRepeat reports whether this call is an identical repeat
// of a call that already failed maxIdenticalFailures times
// this turn. When it is, the guard trips: the caller refuses
// the call without executing it and ends the turn with the
// returned error after the batch's results are appended.
func (s *toolTurnState) checkRepeat(toolName, arguments string) *FailLoopError {
	key := failKey(toolName, arguments)
	if s.failures[key] < maxIdenticalFailures {
		return nil
	}
	if s.tripped == nil {
		s.tripped = &FailLoopError{
			Tool:      tools.BoundEchoedName(permissions.NormalizeToolName(toolName)),
			Attempts:  s.failures[key],
			LastError: boundFailText(s.lastFail[key]),
		}
	}
	return s.tripped
}

// identicalAllowance is how many more identical calls may be
// decided before their outcomes are known: the guard threshold
// minus failures already recorded this turn. Wave formation
// caps identical calls per wave at this allowance (P2-2), so
// intra-wave failures are recorded before further identical
// calls are decided — serial equivalence inside a parallel
// batch. Zero or negative means the next identical call is the
// refused repeat that trips the guard.
func (s *toolTurnState) identicalAllowance(toolName, arguments string) int {
	return maxIdenticalFailures - s.failures[failKey(toolName, arguments)]
}

// recordOutcome folds one finished call into the guard: a
// call counted as a loop failure (p.failed, a gate denial —
// retrying a denied call unchanged only re-prompts — or a
// loopCounted graceful refusal such as the fetch budget)
// increments its identical-call count; a success clears it,
// because the world changed. The stored last-failure text is
// bounded here, at record time, so the map never holds a full
// tool result per key for the rest of the turn.
// countSameError is narrower than countAsFailure: the graceful
// fetch-budget refusal (loopCounted) arms the identical-call
// guard but is not a tool error, so repeating it with different
// URLs must not trip the same-error stop — the model is told to
// answer from what it has, and a batch of sibling fetches over
// budget is one decision, not an error loop.
func (s *toolTurnState) recordOutcome(toolName, arguments string, countAsFailure, countSameError bool, resultText string) {
	// Round 305: fold launch/browser legs into the fail-fast guard
	// on every outcome (failure arms a leg, success clears it).
	s.recordDesktopOutcome(toolName, countAsFailure, resultText)
	key := failKey(toolName, arguments)
	if countAsFailure {
		// r1195: a failure does not reset the task-scoped
		// identical-success counts (repeat1182.go); the
		// identical-failure guard owns the failure itself.
		// r432: second invalid browser call trips terminally.
		s.recordInvalidBrowser432(toolName, arguments, resultText)
		// r592: third consecutive invalid-argument call (any
		// tool, varying payload) trips terminally.
		s.recordInvalidCall592(toolName, arguments, resultText)
		// Round 310: a failure is a different outcome; the
		// fail-loop/same-error guards own it, so disarm the
		// same-verdict arm rather than let it go stale.
		s.rv = repeatVerdictState{}
		s.nd = navDedupState{}
		s.failures[key]++
		s.lastFail[key] = boundFailText(resultText)
		if countSameError {
			s.recordSameError(toolName, resultText)
		}
		return
	}
	delete(s.failures, key)
	delete(s.lastFail, key)
	// r592: a success is correction/progress proof; the
	// consecutive invalid-argument count resets.
	s.invalidCalls592 = 0
	// Round 290: fold the success into the observation-loop guard
	// (observation success may arm it; any other success is progress
	// and resets it).
	s.recordObservationSuccess(toolName, arguments, resultText)
	// Round 310: fold the success into the same-action/
	// same-verdict repetition guard (a non-progress verdict on
	// browser/input may arm it; any other success resets it).
	s.recordRepeatVerdictSuccess(toolName, arguments, resultText)
	// r400: fold the success into the repeat-plain-navigate
	// dedup guard (a plain navigate arms it; any other success
	// is intervening observation/progress and resets it).
	s.recordNavDedupSuccess400b(toolName, arguments)
	// r1182/r1195: fold the success into the task-scoped
	// identical-success counts (repeat1182.go).
	s.recordRepeatSuccess1182(toolName, arguments, resultText)
	// Round 221 dedup bookkeeping on success: a dedupable
	// success arms the stub for an identical repeat; any other
	// success may have changed the world (a write, a launch, a
	// shell command), so earlier read results are stale and the
	// dedup set clears — write-then-re-list still works.
	if dedupableTool(toolName) {
		if s.successes == nil {
			s.successes = map[string]bool{}
		}
		s.successes[dedupKey1246(toolName, arguments)] = true
	} else {
		clear(s.successes)
	}
}

// maxSameErrorRepeats is the same-error threshold: the identical
// error text this many times in one turn stops the loop. Three,
// not two: two identical failures can be a transient retry the
// model then routes around; the third identical error with no
// progress is a loop burning a full prompt resend per step.
const maxSameErrorRepeats = 3

// recordSameError counts one failure's normalised error text
// across every tool and argument set this turn. Varying the
// arguments (a new path, a new attempt number) does not evade
// it — that evasion is exactly the loop class the identical-
// call guard misses. On the threshold it trips the guard: the
// batch returns the typed error after appending results, later
// waves refuse without executing, and no further provider step
// re-sends the prompt. An empty error text never counts (a
// failure with no text carries no identical-error signal).
func (s *toolTurnState) recordSameError(toolName, resultText string) {
	sig := normaliseErrorSignature(resultText)
	if sig == "" {
		return
	}
	if s.errCounts == nil {
		s.errCounts = map[string]int{}
	}
	s.errCounts[sig]++
	if s.errCounts[sig] >= maxSameErrorRepeats && s.tripped == nil {
		s.tripped = &FailLoopError{
			Tool:      tools.BoundEchoedName(permissions.NormalizeToolName(toolName)),
			Attempts:  s.errCounts[sig],
			LastError: boundFailText(resultText),
			SameError: true,
		}
	}
}

// normaliseErrorSignature folds case and whitespace runs so
// trivially reformatted repeats still match, and bounds the
// signature length. Digits are NOT folded: "failure 1" and
// "failure 2" are different errors, and folding them would stop
// legitimate varied-failure turns.
func normaliseErrorSignature(s string) string {
	s = strings.Join(strings.Fields(strings.ToLower(strings.TrimSpace(s))), " ")
	if len(s) > maxFailTextBytes {
		s = s[:maxFailTextBytes]
	}
	return s
}

// maxFailTextBytes bounds failure text stored for / carried in
// the stop report, ellipsis included.
const maxFailTextBytes = 512

// boundFailText caps the failure text carried in the stop
// report; the full text is already in history as the tool
// result. The cut is UTF-8 safe: it never splits a rune.
func boundFailText(s string) string {
	s = strings.TrimSpace(s)
	if len(s) <= maxFailTextBytes {
		return s
	}
	cut := maxFailTextBytes - len("…")
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + "…"
}

// chmodPlainDirNoFollow chmods a plain directory via a
// NOFOLLOW non-blocking fd (statecap28 r277); a symlink/FIFO
// plant is refused, never followed.
func chmodPlainDirNoFollow(dir string, perm os.FileMode) error {
	d, err := filelock.OpenFile(dir, os.O_RDONLY|filelock.NoFollow|filelock.Nonblock, 0)
	if err != nil {
		return err
	}
	defer d.Close()
	if info, err := d.Stat(); err != nil {
		return err
	} else if !info.IsDir() {
		return fmt.Errorf("%q is not a directory; refusing to chmod", dir)
	}
	return d.Chmod(perm)
}
