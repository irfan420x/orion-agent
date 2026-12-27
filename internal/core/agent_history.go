package core

import (
	"bytes"
	"fmt"
	"strings"

	"github.com/irfan/orion/internal/model"
	"github.com/irfan/orion/internal/permissions"
)

// defercap635 bounds for the pending deferred-call list. A
// provider response's tool-call count is provider-controlled:
// execution is capped per step (maxToolCallsPerStep), but every
// excess call used to be deferred with its raw name and arguments
// retained, deduped in O(n^2), and later joined by raw name into
// the reminder message and the log. One response (body cap 4MiB)
// could defer tens of thousands of calls or a megabyte-scale
// name. Deferred calls are never executed from this list — the
// reminder lists names only and the model re-derives arguments —
// so bounding what is stored loses no execution state. 32 is
// four steps' worth of executed calls, far beyond any real plan.
const (
	maxDeferredToolCalls   = 32
	maxDeferredNameBytes   = 64
	maxDeferredArgsBytes   = 256
	deferredTruncatedMark  = "…"
	deferredArgsLengthMark = "…[%d bytes]"
)

// boundDeferredCall returns c with name and arguments bounded for
// storage in the deferred list. The arguments bound keeps a
// prefix plus the original length, so distinct long-argument
// calls of different lengths still dedupe/removal-match
// distinctly. Applied identically on append and remove, so
// matching behaviour for ordinary calls is unchanged.
func boundDeferredCall(c model.ToolCall) model.ToolCall {
	if len(c.Name) > maxDeferredNameBytes {
		c.Name = strings.ToValidUTF8(c.Name[:maxDeferredNameBytes], "") + deferredTruncatedMark
	}
	if len(c.Arguments) > maxDeferredArgsBytes {
		c.Arguments = strings.ToValidUTF8(c.Arguments[:maxDeferredArgsBytes], "") +
			fmt.Sprintf(deferredArgsLengthMark, len(c.Arguments))
	}
	return c
}

// appendDeferred adds calls to the pending list, skipping any call
// already pending with the same name and arguments (the model
// re-issuing the same plan on a later turn). The list is capped
// at maxDeferredToolCalls; calls beyond the cap are dropped (the
// reminder is a nudge, not a queue — see defercap635 above).
func appendDeferred(deferred []model.ToolCall, calls ...model.ToolCall) []model.ToolCall {
	for _, raw := range calls {
		if len(deferred) >= maxDeferredToolCalls {
			break
		}
		c := boundDeferredCall(raw)
		dup := false
		for _, d := range deferred {
			// Folded comparison: the registry folds names, so a
			// re-issued "WEB_FETCH" is the same pending call.
			if permissions.NormalizeToolName(d.Name) == permissions.NormalizeToolName(c.Name) && d.Arguments == c.Arguments {
				dup = true
				break
			}
		}
		if !dup {
			deferred = append(deferred, c)
		}
	}
	return deferred
}

// removeDeferred drops the pending call the model just executed
// (matched by name and arguments), if it was pending.
func removeDeferred(deferred []model.ToolCall, executed model.ToolCall) []model.ToolCall {
	executed = boundDeferredCall(executed)
	for i, d := range deferred {
		if permissions.NormalizeToolName(d.Name) == permissions.NormalizeToolName(executed.Name) && d.Arguments == executed.Arguments {
			return append(deferred[:i], deferred[i+1:]...)
		}
	}
	return deferred
}

// repairHistory removes history entries that would make the next
// provider call fail outright, and returns how many messages were
// dropped or stripped:
//
//   - an assistant message whose tool calls have no tool result
//     immediately following them (a dangling call, left by a run
//     that ended between storing the assistant message and storing
//     its result) has those calls stripped; the message itself is
//     dropped when stripping leaves it empty;
//   - a tool result whose ID no assistant message in the window
//     requested — or a tool message with no assistant message before
//     it at all (its turn aged out of the window, or the assistant
//     message was never stored) — is dropped.
//
// Satisfaction is positional (a result only satisfies the assistant
// message it immediately follows), because IDs are not globally
// unique: Ollama synthesises call-1, call-2, ... per turn, so the
// same ID can appear in several turns. Well-formed history passes
// through byte-identical.
func repairHistory(msgs []model.Message) ([]model.Message, int) {
	out := make([]model.Message, 0, len(msgs))
	repaired := 0
	for i := 0; i < len(msgs); {
		m := msgs[i]
		if m.Role == "assistant" && len(m.ToolCalls) > 0 {
			// Tool results immediately following this message.
			j := i + 1
			following := map[string]bool{}
			for j < len(msgs) && msgs[j].Role == "tool" {
				following[msgs[j].ToolCallID] = true
				j++
			}
			requested := map[string]bool{}
			for _, tc := range m.ToolCalls {
				requested[tc.ID] = true
			}
			var kept []model.ToolCall
			for _, tc := range m.ToolCalls {
				if following[tc.ID] {
					kept = append(kept, tc)
				}
			}
			switch {
			case len(kept) == len(m.ToolCalls):
				out = append(out, m)
			case len(kept) > 0 || strings.TrimSpace(m.Content) != "":
				repaired++
				m2 := m
				m2.ToolCalls = kept
				out = append(out, m2)
			default:
				// Dropped: an empty assistant message whose tool
				// calls never got results.
				repaired++
			}
			// Keep only the following results this message
			// requested; anything else is an orphan.
			for k := i + 1; k < j; k++ {
				if requested[msgs[k].ToolCallID] {
					out = append(out, msgs[k])
				} else {
					repaired++
				}
			}
			i = j
			continue
		}
		if m.Role == "tool" {
			// A tool result with no assistant message before it
			// in this window.
			repaired++
			i++
			continue
		}
		out = append(out, m)
		i++
	}
	return out, repaired
}

// messageTokens estimates the tokens one message costs in a
// provider request: its content plus any tool-call names and
// arguments, plus a small per-message allowance for the role and
// framing the provider adds. It uses model.CountTokens — the same
// ~4-runes-per-token estimate the model layer uses when a provider
// does not report usage — so the budget is measured in the units
// providers bill and context windows are sized in. A byte budget
// would mis-measure dense non-ASCII text (Bengali in Telegram is
// 3 bytes per rune but roughly one token per few runes), and the
// estimate only has to keep the request comfortably inside the
// window, not predict the provider's exact count.
func messageTokens(m model.Message) int {
	// F30: echoed reasoning_content is resent every later step
	// of the turn, so the history budget must charge for it.
	n := model.CountTokens(m.Content) + model.CountTokens(m.ReasoningContent) + 4
	// Images cost vision tokens the text estimator cannot see:
	// charge the estimated per-image cost so a screenshot-heavy
	// request trims history instead of blowing the window.
	n += len(m.Images) * model.EstimatedTokensPerImage
	for _, tc := range m.ToolCalls {
		n += model.CountTokens(tc.Name) + model.CountTokens(tc.Arguments) + 4
	}
	return n
}

// trimStats reports what trimHistoryToBudget removed from the
// request window.
type trimStats struct {
	dropped   int // messages dropped outright
	truncated int // bytes cut from message contents
}

// historyUnits splits msgs into drop-safe units: an assistant message
// plus the tool results that immediately follow it is one unit — a
// tool call must never be separated from its results, or the next
// provider call is rejected for a dangling call — and every other
// message is its own unit. The system message is always unit 0.
// Units are returned in order, oldest first.
func historyUnits(msgs []model.Message) [][2]int {
	var units [][2]int
	for i := 0; i < len(msgs); {
		end := i + 1
		if msgs[i].Role == "assistant" && len(msgs[i].ToolCalls) > 0 {
			for end < len(msgs) && msgs[end].Role == "tool" {
				end++
			}
		}
		units = append(units, [2]int{i, end})
		i = end
	}
	return units
}

// trimHistoryToBudget returns a copy of msgs whose estimated token
// cost fits within budget, degrading gracefully instead of failing
// the turn when history (or a single tool result) grows past it:
//
//   - the system prompt is never dropped and never truncated — it
//     carries the identity and the rules. The fact-aware recall
//     sections ride as their own system messages after the history
//     (see run) and share the protection: system-role content is
//     never dropped or truncated, because the user's question may
//     depend on a recalled fact — the oldest turns pay for recall,
//     never the recall itself;
//   - the latest user turn is never dropped, and neither is the
//     most recent turn as a whole (usually the tool result the
//     model just produced): if it alone exceeds the budget it is
//     truncated by the rule below, not dropped;
//   - tool-call/tool-result pairing is never broken: whole units
//     are dropped (see historyUnits), and content truncation only
//     ever touches a message's Content, never its ToolCalls, so a
//     result always keeps the call that requested it;
//   - when dropping whole turns is not enough — a single tool
//     result (or a huge user turn) is larger than the budget on its
//     own — the largest remaining messages are truncated head-first
//     with a marker carrying the original size, so the loop
//     continues with partial data instead of erroring out.
//
// The caller's slice is never modified: only the request window is
// trimmed, while the agent's transcript and memory keep the full
// history. A history already within budget is returned unchanged
// (a copy, so later mutation of the result cannot affect the
// caller's messages).
func trimHistoryToBudget(msgs []model.Message, budget int) ([]model.Message, trimStats) {
	out := append([]model.Message(nil), msgs...)
	if len(out) == 0 || budget <= 0 {
		return out, trimStats{}
	}
	costs := make([]int, len(out))
	total := 0
	for i, m := range out {
		costs[i] = messageTokens(m)
		total += costs[i]
	}
	if total <= budget {
		return out, trimStats{}
	}
	// The latest user turn is the last user-role message; the loop
	// may have appended a deferred-call reminder after the original
	// input, and that reminder is the turn that must survive. The
	// M-H7 cost note is also user-role but is NOT the user's turn:
	// it never takes this protection from the real question (fix
	// round 1, F8).
	lastUser := -1
	for i := len(out) - 1; i >= 0; i-- {
		if out[i].Role == "user" && !isSoftBudgetNotice(out[i]) {
			lastUser = i
			break
		}
	}
	var stats trimStats
	drop := make([]bool, len(out))
	// Chunked eviction (round 247, cache prefix): the drop
	// amount is rounded UP to a quarter-budget block multiple,
	// anchored at the start of the transcript. Dropping exactly
	// the excess slides the history front by the new content's
	// size on EVERY over-budget step, so message[1] changes
	// every call and a provider prompt cache match stops at the
	// system prompt (measured 4.5k hit / 76k prompt). A plain
	// low-water mark does not fix it either: the trim is
	// recomputed from the full transcript each step, so it
	// slides at the lower total instead. Block quantization
	// pins the front while the excess grows within its block —
	// those steps are append-only and the whole prefix can hit
	// — and the front moves in one chunk per block of growth.
	// The in-turn transcript is append-only, so the anchor is
	// stable exactly where this binds. The cost is the oldest
	// context leaving in one chunk up to a quarter-budget
	// earlier than the slide would have dropped it, and the
	// average prompt shrinks (it oscillates cap-block..cap
	// instead of sitting at the cap). Small budgets keep the
	// old exact-fit behaviour: the cacheable prefix there is
	// too small to trade context for.
	dropTarget := total - budget
	if block := budget / 4; block >= 1024 {
		dropTarget = (dropTarget + block - 1) / block * block
	}
	droppedTokens := 0
	// Phase 1: drop the oldest droppable units until the drop
	// target is met or nothing droppable remains.
	// Units are oldest-first,
	// so the most recent turns survive longest. Three units are
	// never dropped: any unit holding system-role content (the
	// system prompt, the recall sections), the unit holding the
	// latest user turn, and the most recent turn itself (usually
	// the tool result the model just produced — dropping it would
	// leave the model with nothing to continue from; if it alone
	// exceeds the budget, phase 2 truncates it instead).
	units := historyUnits(out)
	for ui, u := range units {
		if droppedTokens >= dropTarget {
			break
		}
		system := false
		for i := u[0]; i < u[1]; i++ {
			if out[i].Role == "system" {
				system = true
				break
			}
		}
		if system {
			continue // system prompt / recall: never dropped
		}
		if lastUser >= u[0] && lastUser < u[1] {
			continue // latest user turn: never dropped
		}
		if ui == len(units)-1 {
			continue // most recent turn: truncate, never drop
		}
		for i := u[0]; i < u[1]; i++ {
			drop[i] = true
			total -= costs[i]
			droppedTokens += costs[i]
			stats.dropped++
		}
	}
	// Phase 2: still over budget — one message alone exceeds it.
	// Truncate the largest remaining non-system message contents,
	// head-first, until the window fits. System-role content is
	// never truncated; the latest user turn is truncated only if
	// it is itself the largest remaining message (dropping it is
	// forbidden, cutting it with a marker beats failing the turn).
	// The loop always makes progress: each cut removes the whole
	// overage plus slack for the marker the truncation itself adds
	// (the marker is fixed text, so a cut smaller than it would
	// grow the message), and the loop stops — accepting a small
	// overage — when a message is at the floor and cutting further
	// cannot shrink the window. It can never spin.
	for total > budget {
		big := -1
		for i := 0; i < len(out); i++ {
			if drop[i] || out[i].Role == "system" || len(out[i].Content) == 0 {
				continue
			}
			if big < 0 || costs[i] > costs[big] {
				big = i
			}
		}
		if big < 0 {
			break
		}
		over := total - budget
		// ~4 runes per token for the overage, plus slack for the
		// marker appended below (~70 chars) so the cut always
		// exceeds what the marker adds.
		cutRunes := over*4 + 128
		r := []rune(out[big].Content)
		if len(r) <= 64 {
			break // cannot cut further without emptying the message
		}
		keep := len(r) - cutRunes
		if keep < 64 {
			keep = 64
		}
		origBytes := len(out[big].Content)
		kept := string(r[:keep])
		out[big].Content = kept + fmt.Sprintf("\n[truncated for context budget: showing first %d bytes of %d total bytes]", len(kept), origBytes)
		stats.truncated += origBytes - len(out[big].Content)
		newCost := messageTokens(out[big])
		if newCost >= costs[big] {
			// At the floor: the marker now costs more than the
			// cut saves. Stop and accept the small overage
			// rather than looping forever.
			break
		}
		total -= costs[big] - newCost
		costs[big] = newCost
	}
	if stats.dropped == 0 && stats.truncated == 0 {
		return out, stats
	}
	kept := make([]model.Message, 0, len(out))
	for i, m := range out {
		if !drop[i] {
			kept = append(kept, m)
		}
	}
	return kept, stats
}

// recentWindowBudget is the token budget for the recent-history
// window fed to the model each turn (M-H6): an eighth of the
// history budget, floored so a tiny configured budget still
// carries a few turns and capped flat at 4096 so a huge context
// window does not re-inflate per-turn cost (histcap r245: the
// saturated derived leg, 65536/8 = 8192, was 62.4% of every
// call and is resent on every step; 4096 keeps a simple turn
// under 25k while recall covers older facts). Budgets at or
// below 32768 already yielded at most 4096 and are unchanged.
// (Cap restored r252: cacheprefix promotion 34a4abc, based on a
// pre-histcap file, had reverted it to 8192; chunked eviction is
// budget-relative — block = budget/2 — so it is preserved as-is.)
// The window is continuity, not archive, and the rest of the
// history budget is headroom for the system prompt, recall, and
// in-turn tool results. trimHistoryToBudget remains the
// per-step backstop.
func recentWindowBudget(maxHistory int) int {
	budget := maxHistory / 8
	if budget < 1024 {
		budget = 1024
	}
	if budget > 4096 {
		budget = 4096
	}
	return budget
}

// selectRecentWindow picks the recent-history window by token
// budget instead of the old fixed last-10 messages (M-H6).
// Units are historyUnits, so an assistant tool-call message and
// its tool results are kept or dropped together — the window
// never orphans a tool result or dangles a call (repairHistory
// remains the backstop for stored damage). The most recent unit
// is always kept whole even when it alone exceeds the budget:
// dropping the latest turn loses continuity, and
// trimHistoryToBudget truncates its content per step if the
// request still does not fit.
//
// The front is block-quantized (round 247, cache prefix): the
// old newest-first fill to exactly the budget slid the front by
// one unit every turn once the window was full, so the first
// history message changed every call and no provider prompt
// cache could match past the system prompt. Instead the front
// offset (in cumulative tokens from the start of history, and
// likewise in message count for the maxRecentMessages ceiling)
// is rounded up to a block boundary — half the token budget,
// 8 messages — so the front stays pinned while new turns
// append, and moves in one chunk per block of new history.
// The window never exceeds the budget or the ceiling; it
// oscillates between roughly half and full. Stateless: the
// same history always selects the same window, and appending
// a turn changes the front only at a block boundary.
func selectRecentWindow(msgs []model.Message, budget int) []model.Message {
	if len(msgs) == 0 {
		return nil
	}
	units := historyUnits(msgs)
	// Cumulative token offset of each unit's first message.
	offsets := make([]int, len(units))
	total := 0
	for ui, u := range units {
		offsets[ui] = total
		for i := u[0]; i < u[1]; i++ {
			total += messageTokens(msgs[i])
		}
	}
	// Minimum front offset each leg demands, rounded up to its
	// block boundary. A leg that does not bind demands nothing.
	dropTokens := 0
	if excess := total - budget; excess > 0 {
		block := budget / 2
		if block < 1 {
			block = 1
		}
		dropTokens = (excess + block - 1) / block * block
	}
	dropMsgs := 0
	if excess := len(msgs) - maxRecentMessages; excess > 0 {
		const countBlock = 8
		dropMsgs = (excess + countBlock - 1) / countBlock * countBlock
	}
	// First unit at or past both demanded offsets, but never
	// past the most recent unit (kept whole, see above).
	start := units[len(units)-1][0]
	for ui, u := range units {
		if offsets[ui] >= dropTokens && u[0] >= dropMsgs {
			start = u[0]
			break
		}
	}
	return append([]model.Message(nil), msgs[start:]...)
}

// windowPinLen is how many leading window messages the pin
// remembers: enough that an identical sequence elsewhere in
// history is vanishingly unlikely, few enough to compare cheap.
const windowPinLen = 4

// selectRecentWindowPinned is selectRecentWindow with a pinned
// front across turns (round 247, cache prefix). The stateless
// block quantization in selectRecentWindow anchors to the start
// of retained history, but the memory store FIFO-caps retained
// history (memory.MaxMessages), so once the store is full the
// anchor itself slides every turn and the window front slides
// with it. The pin anchors to content instead: the first
// windowPinLen messages of last turn's window are re-found in
// this turn's history (at a unit boundary), and while the
// window from there fits the budget and the message ceiling it
// is kept verbatim — the request prefix then only appends.
// When it no longer fits, the front advances in one chunk to
// half the budget (and 8 messages under the ceiling) and
// re-pins. When the pin is absent or not found — first turn,
// compaction rewrote history, session boundary, agent rebuilt
// on a provider switch — it falls back to selectRecentWindow
// and pins that front: one slide, then pinned again.
//
// Called only from run() while runMu is held; a.windowPin
// needs no lock of its own.
func (a *Agent) selectRecentWindowPinned(msgs []model.Message, budget int) []model.Message {
	if len(msgs) == 0 {
		a.windowPin = nil
		return nil
	}
	if start, ok := a.findWindowPin(msgs, budget); ok {
		win := msgs[start:]
		if windowFits(win, budget) {
			return append([]model.Message(nil), win...)
		}
		// Chunk-advance: drop oldest units until half budget /
		// ceiling-8, never past the most recent unit.
		units := historyUnits(win)
		// Suffix token sums per unit, computed once: recounting
		// each suffix would re-scan every large tool result.
		suffixTokens := make([]int, len(units)+1)
		for ui := len(units) - 1; ui >= 0; ui-- {
			suffixTokens[ui] = suffixTokens[ui+1]
			for i := units[ui][0]; i < units[ui][1]; i++ {
				suffixTokens[ui] += messageTokens(win[i])
			}
		}
		adv := units[len(units)-1][0]
		for ui, u := range units {
			if suffixTokens[ui] <= budget/2 && len(win)-u[0] <= maxRecentMessages-8 {
				adv = u[0]
				break
			}
		}
		win = win[adv:]
		a.pinWindow(win)
		return append([]model.Message(nil), win...)
	}
	win := selectRecentWindow(msgs, budget)
	a.pinWindow(win)
	return win
}

// findWindowPin locates the pinned front in msgs: the earliest
// unit boundary whose following messages match the pin AND
// whose suffix fits the budget and ceiling (an identical
// sequence earlier in history with an over-budget suffix is
// not the pin), or, when no match fits, the latest match —
// the caller chunk-advances from there. ok=false when the pin
// is empty or absent from msgs.
func (a *Agent) findWindowPin(msgs []model.Message, budget int) (int, bool) {
	if len(a.windowPin) == 0 {
		return 0, false
	}
	latest := -1
	for _, u := range historyUnits(msgs) {
		start := u[0]
		if start+len(a.windowPin) > len(msgs) {
			break
		}
		match := true
		for i, pin := range a.windowPin {
			if !sameMessage(msgs[start+i], pin) {
				match = false
				break
			}
		}
		if !match {
			continue
		}
		if windowFits(msgs[start:], budget) {
			return start, true
		}
		latest = start
	}
	if latest >= 0 {
		return latest, true
	}
	return 0, false
}

// pinWindow remembers win's first windowPinLen messages as the
// front to re-find next turn. The copies share immutable
// strings with history; only the slice is new.
func (a *Agent) pinWindow(win []model.Message) {
	n := len(win)
	if n > windowPinLen {
		n = windowPinLen
	}
	a.windowPin = append([]model.Message(nil), win[:n]...)
}

// windowFits reports whether win is within the token budget
// and the message ceiling — or is a single unit, which is
// always kept whole even over budget (selectRecentWindow's
// newest-unit rule, applied here to a pinned suffix that has
// shrunk to one unit).
func windowFits(win []model.Message, budget int) bool {
	if len(historyUnits(win)) <= 1 {
		return true
	}
	return len(win) <= maxRecentMessages && windowTokensOf(win) <= budget
}

func windowTokensOf(msgs []model.Message) int {
	n := 0
	for _, m := range msgs {
		n += messageTokens(m)
	}
	return n
}

// sameMessage is exact message equality for pin matching:
// role, content, tool-call identity and arguments, and image
// bytes. Anything less exact could pin the window to a
// look-alike message and silently change the prefix.
func sameMessage(x, y model.Message) bool {
	if x.Role != y.Role || x.Content != y.Content || x.ToolCallID != y.ToolCallID {
		return false
	}
	if len(x.ToolCalls) != len(y.ToolCalls) || len(x.Images) != len(y.Images) {
		return false
	}
	for i := range x.ToolCalls {
		if x.ToolCalls[i] != y.ToolCalls[i] {
			return false
		}
	}
	for i := range x.Images {
		if x.Images[i].MIMEType != y.Images[i].MIMEType ||
			!bytes.Equal(x.Images[i].Data, y.Images[i].Data) {
			return false
		}
	}
	return true
}
