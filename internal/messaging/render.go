// Package messaging — the Telegram "terminal" card.
//
// One card message per agent turn — subagent child activity folds
// into the parent card, never a per-child card. The gateway creates
// the card lazily on the first ToolCallStarted event and edits it in
// place as the turn progresses. Rendering is capped/collapsed
// (card-UX fix, owner FAILED row 2026-12-14): header counts, an
// "earlier calls" line, only the last few tools, one line per tool —
// no raw Shell blockquote blocks, however tool-heavy the turn. This
// file is pure rendering: no network, no token.
//
// Safety: every model/tool-derived string is passed through
// RedactDisplayText (secrets + credential-file paths) and then HTML
// escaped before it is wrapped in tags, so a tool argument can never
// break out of the card markup or leak a secret into the chat.
package messaging

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/irfan/orion/internal/core"
	"github.com/irfan/orion/internal/model"
	"github.com/irfan/orion/internal/tools"
)

// TurnFunc runs one user turn. images carries any photo attached to
// the triggering message (nil for a text-only turn); emit receives
// live core.ProgressEvents; the gateway renders them into the
// terminal card. Returning stats != nil appends the runtime footer
// to the final reply; nil means no footer.
type TurnFunc func(ctx context.Context, chatID int64, text string, images []model.ImageContent, emit func(core.ProgressEvent)) (reply string, stats *core.TurnStats, err error)

// FormatFooter renders the one-line runtime footer appended to a
// final reply: tokens + cache hit are user-facing, e.g.
// "— 1,240 tokens" or, when the provider reported a cache hit,
// "— 10,534 tokens (10,527 cached)"; a custom
// aggregator turn also names its routed serving model(s)
// (hcnauto515/523 below). Pre-turn estimate, steps, duration,
// sandbox and redaction are deliberately NOT shown here — they
// stay in the daemon turn log (logTurnUsage), where they are
// auditable without cluttering
// every reply. An estimated count is marked "(est.)" and
// subagent tokens are broken out ("incl. 300 subagent"): both
// are part of the token number itself, so the footer total stays
// honest about what it includes. A cache split renders
// whenever the provider reported one — including a measured
// zero hit ("0 cached", footer1179: owner footer = tokens +
// cache hit; hiding reported-zero left the r1178 live footer
// tokens-only). An UNREPORTED split stays tokens-only: unknown
// is not zero, never fabricate "0 cached". Returns "" when
// stats is nil.
func FormatFooter(stats *core.TurnStats) string {
	if stats == nil {
		return ""
	}
	tokens := formatThousands(stats.Tokens) + " tokens"
	if stats.UsageSource == model.UsageSourceEstimated || stats.UsageSource == model.UsageSourceMixed {
		tokens += " (est.)"
	}
	if stats.SubagentTokens > 0 {
		tokens += fmt.Sprintf(" (incl. %s subagent)", formatThousands(stats.SubagentTokens))
	}
	if stats.CacheReported {
		tokens += fmt.Sprintf(" (%s cached)", formatThousands(stats.CacheHitTokens))
		if covered := stats.CacheCoveredPromptTokens; covered > 0 && covered < stats.PromptTokens {
			tokens += fmt.Sprintf(" (cache data for %s prompt tokens)", formatThousands(covered))
		}
	}
	// hcnauto515/523: a custom aggregator turn names the routed
	// model (provider/model, consistent with the /model card) —
	// with server-side selection the concrete model is the one
	// fact the operator cannot see from config alone. Distinct
	// serving models are named (deduped, first-served order,
	// "+"-joined) so a multi-model turn hides none; otherwise
	// the configured form (custom/auto) is shown, and with
	// neither reported only bare "custom" — never a guessed
	// auto for a possibly pinned entry. Normal providers keep
	// the tokens+cache-only footer.
	// footer533 (Vega hcnauto523 residual 1): the list is
	// bounded and sanitised — case-insensitive dedupe (first
	// form kept), control runes stripped from provider-reported
	// names so a newline cannot break the one-line footer, at
	// most maxFooterServingModels533 named with a "+N more"
	// remainder, each name rune-capped. A name that sanitises
	// to empty is dropped, never rendered as an empty custom/.
	if strings.EqualFold(strings.TrimSpace(stats.Provider), "custom") {
		seen := map[string]bool{}
		var serving []string
		for _, m := range stats.ServingModels {
			m = sanitizeFooterModel533(m)
			if m == "" {
				continue
			}
			if key := strings.ToLower(m); !seen[key] {
				seen[key] = true
				serving = append(serving, m)
			}
		}
		switch {
		case len(serving) > maxFooterServingModels533:
			tokens += " · custom/" + strings.Join(serving[:maxFooterServingModels533], "+") +
				fmt.Sprintf("+%d more", len(serving)-maxFooterServingModels533)
		case len(serving) > 0:
			tokens += " · custom/" + strings.Join(serving, "+")
		case sanitizeFooterModel533(stats.Model) != "":
			tokens += " · custom/" + sanitizeFooterModel533(stats.Model)
		default:
			tokens += " · custom"
		}
	}
	return "— " + tokens
}

// footer533 bounds for the custom serving-model footer list.
const (
	maxFooterServingModels533 = 3
	maxFooterModelRunes533    = 48
)

// sanitizeFooterModel533 trims a provider-reported model name,
// strips control runes (a newline must not break the one-line
// footer) and caps it at maxFooterModelRunes533 runes with an
// ellipsis. Ordinary names pass through byte-identical.
func sanitizeFooterModel533(name string) string {
	name = strings.TrimSpace(name)
	name = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, name)
	name = strings.TrimSpace(name)
	if runes := []rune(name); len(runes) > maxFooterModelRunes533 {
		name = string(runes[:maxFooterModelRunes533-1]) + "…"
	}
	return name
}

// formatThousands renders n with "," thousands separators ("1240" ->
// "1,240").
func formatThousands(n int) string {
	if n < 0 {
		return "-" + formatThousands(-n)
	}
	s := strconv.Itoa(n)
	if len(s) <= 3 {
		return s
	}
	var b strings.Builder
	rem := len(s) % 3
	if rem > 0 {
		b.WriteString(s[:rem])
	}
	for i := rem; i < len(s); i += 3 {
		if b.Len() > 0 {
			b.WriteByte(',')
		}
		b.WriteString(s[i : i+3])
	}
	return b.String()
}

// maxCardRunes is the Telegram card budget: Telegram caps a message at
// 4096 runes, and 4000 leaves margin for markup and the footer path.
const maxCardRunes = 4000

// maxCommandRunes caps a displayed shell command; maxPathRunes caps a
// displayed path; maxSummaryRunes caps a generic argument summary.
const (
	maxCommandRunes = 60
	maxPathRunes    = 80
	maxSummaryRunes = 60
)

// maxStoredDisplayRunes caps a display string at ingestion: render
// never shows more than 200 runes of it, so storing an unbounded
// model-supplied command/path only wastes memory and group-compare
// time (card-UX fix round 1).
const maxStoredDisplayRunes = 512

// cardHeader is the first line of every card; a card with tool
// entries appends its counts ("· 59 tools · 1 failed · 3 subagent").
const cardHeader = "💻 <b>terminal</b>"

// maxCardGroups caps how many tool groups a card shows: the last
// maxCardGroups, with everything older collapsed into one
// "… N earlier tool calls" line. A 59-tool turn is a short card,
// not a wall (card-UX fix).
const maxCardGroups = 8

// cardEntry is one tool call in a turn.
type cardEntry struct {
	toolName string
	// display is the redacted plain-text summary (command, path,
	// expression, ...) before HTML escaping and per-kind truncation.
	display string
	// finished reports whether the ToolCallFinished event arrived;
	// failed reports whether it carried an error.
	finished bool
	failed   bool
	// argsHash is a bounded fingerprint (SHA-256 hex) of the raw
	// JSON arguments, used to match a ToolCallFinished event to
	// the entry its ToolCallStarted event created. The raw string
	// itself is model-supplied and unbounded — storing it per
	// entry held megabytes for a huge-argument turn (card-UX fix
	// round 2); the fingerprint still distinguishes calls whose
	// arguments differ only far into a huge string.
	argsHash string
	// child marks a subagent child's tool call, forwarded into the
	// parent card (rendered with a ↳ prefix, counted separately).
	child bool
}

// TerminalCard accumulates the entries for one turn and renders the
// terminal card HTML.
type TerminalCard struct {
	entries []cardEntry
}

// Add consumes one ProgressEvent. Only ToolCallStarted events create
// entries; ToolCallFinished updates the matching entry's status — a
// finished entry keeps its text, a failed one gets a " — failed"
// suffix at render time. (Orion Core shows no checkmarks, so successful
// entries get no marker at all.) Compaction events create entries
// too, so the warning band and the auto-compaction itself reach the
// user on the card instead of only in the daemon log: a warning
// (EventCompactionWarning) says compaction is approaching, or — when
// it carries an error — that the circuit breaker tripped and
// /compress is the remedy; EventAutoCompacted says older turns were
// summarised before being dropped. Other event kinds are ignored.
func (c *TerminalCard) Add(ev core.ProgressEvent) {
	switch ev.Kind {
	case core.EventCompactionWarning:
		// The warning carries an error only when the circuit
		// breaker tripped: that entry renders failed, so the
		// tripped state is unmissable on the card.
		display := "history nearly full — auto-compaction approaching"
		failed := false
		if ev.Err != nil {
			display = singleLineDisplay(RedactDisplayText(ev.Err.Error()))
			failed = true
		}
		c.entries = append(c.entries, cardEntry{
			toolName: "compaction",
			display:  display,
			finished: true,
			failed:   failed,
		})
	case core.EventAutoCompacted:
		c.entries = append(c.entries, cardEntry{
			toolName: "compaction",
			display:  "older turns summarised before being dropped from working history",
			finished: true,
		})
	case core.EventToolCallStarted:
		c.entries = append(c.entries, cardEntry{
			// Bound the echoed name at ingestion (card-UX fix
			// round 1): a model-supplied 5,000-rune tool name
			// rendered a 5,032-rune card past the 4000 budget
			// because only the display text was truncated.
			// BoundEchoedName also redacts and replaces
			// non-printables (newline fake-line injection via
			// the name). Started/finished bound identically,
			// so matching below still pairs them.
			toolName: tools.BoundEchoedName(ev.ToolName),
			display:  entryDisplay(ev.ToolName, ev.Arguments),
			argsHash: argsFingerprint(ev.Arguments),
			child:    ev.Child,
		})
	case core.EventToolCallFinished:
		// Match the most recent unfinished entry for this tool call.
		boundedName := tools.BoundEchoedName(ev.ToolName)
		for i := len(c.entries) - 1; i >= 0; i-- {
			e := &c.entries[i]
			if !e.finished && e.toolName == boundedName && e.argsHash == argsFingerprint(ev.Arguments) && e.child == ev.Child {
				e.finished = true
				e.failed = ev.Err != nil
				return
			}
		}
		// No matching started entry (e.g. the handler was attached
		// mid-turn): record the call so the failure is still visible.
		if ev.Err != nil {
			c.entries = append(c.entries, cardEntry{
				toolName: boundedName,
				display:  entryDisplay(ev.ToolName, ev.Arguments),
				argsHash: argsFingerprint(ev.Arguments),
				finished: true,
				failed:   true,
				child:    ev.Child,
			})
		}
	}
}

// argsFingerprint returns the bounded match key for a raw
// arguments string (see cardEntry.argsHash).
func argsFingerprint(args string) string {
	sum := sha256.Sum256([]byte(args))
	return hex.EncodeToString(sum[:])
}

// singleLineDisplay collapses all whitespace runs (newlines
// included) to single spaces and caps the stored length: a
// display string must never inject fake card lines (a query
// containing "\n💻 terminal · 0 tools" rendered as a second
// header — card-UX fix round 1).
func singleLineDisplay(s string) string {
	return truncateRunes(strings.Join(strings.Fields(s), " "), maxStoredDisplayRunes)
}

// entryDisplay extracts the human-readable summary for a tool call
// from its JSON arguments and redacts it for display.
func entryDisplay(toolName, argsJSON string) string {
	return singleLineDisplay(entryDisplayRaw(toolName, argsJSON))
}

func entryDisplayRaw(toolName, argsJSON string) string {
	args := parseArgs(argsJSON)
	switch {
	case isShellTool(toolName):
		cmd := argString(args, "command")
		// Only the first line: a multi-line command is one block.
		if i := strings.IndexByte(cmd, '\n'); i >= 0 {
			cmd = cmd[:i]
		}
		return RedactDisplayText(cmd)
	case toolName == "file_write" || toolName == "file_edit":
		return RedactDisplayText(argString(args, "path"))
	case toolName == "calculator":
		return RedactDisplayText(argString(args, "expression"))
	case toolName == "web_search":
		return RedactDisplayText(argString(args, "query"))
	case toolName == "web_fetch":
		return RedactDisplayText(argString(args, "url"))
	default:
		return RedactDisplayText(argSummary(argsJSON))
	}
}

// isShellTool reports whether the tool is a shell tool (shell_exec and
// any other *shell* tool).
func isShellTool(toolName string) bool {
	return strings.Contains(toolName, "shell")
}

// parseArgs decodes a JSON-object arguments string into a string map.
// Non-string values are rendered as JSON. A malformed or non-object
// arguments string yields an empty map.
func parseArgs(argsJSON string) map[string]string {
	var raw map[string]json.RawMessage
	if err := json.Unmarshal([]byte(argsJSON), &raw); err != nil {
		return map[string]string{}
	}
	out := make(map[string]string, len(raw))
	for k, v := range raw {
		var s string
		if err := json.Unmarshal(v, &s); err == nil {
			out[k] = s
			continue
		}
		out[k] = string(v)
	}
	return out
}

// argString returns args[key], or "" when absent.
func argString(args map[string]string, key string) string {
	return args[key]
}

// argSummary collapses the raw JSON arguments to a single line for the
// generic "🔧 tool ..." rendering.
func argSummary(argsJSON string) string {
	fields := strings.Fields(argsJSON)
	return strings.Join(fields, " ")
}

// truncateRunes shortens s to at most n runes, appending "…" when it
// truncates. The ellipsis counts inside the budget (keeping n
// runes and appending it returned n+1 — same bug class as core's
// capRunes, card-UX fix round 2; toast callers cap at Telegram's
// 200). Rune-based, so multi-byte text is never split mid-rune.
func truncateRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	if n <= 0 {
		return ""
	}
	return string(r[:n-1]) + "…"
}

// escapeHTML escapes &, <, > in model/tool-derived text before it is
// wrapped in Telegram HTML tags.
func escapeHTML(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		switch r {
		case '&':
			b.WriteString("&amp;")
		case '<':
			b.WriteString("&lt;")
		case '>':
			b.WriteString("&gt;")
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

// renderEntry renders one entry, truncating its display text to at
// most maxDisplay runes when maxDisplay >= 0 (no limit when negative).
// The returned string is a complete HTML fragment (or plain line).
func renderEntry(e cardEntry, maxDisplay int) string {
	trunc := func(s string, n int) string {
		if maxDisplay >= 0 && maxDisplay < n {
			n = maxDisplay
		}
		return truncateRunes(s, n)
	}
	switch {
	case isShellTool(e.toolName):
		// One line, never a blockquote block: a tool-heavy turn
		// rendered as stacked Shell blocks flooded the chat and
		// buried the answer (card-UX fix). The command itself is
		// still shown, redacted and truncated, inline.
		cmd := trunc(e.display, maxCommandRunes)
		return "🖥 <code>" + escapeHTML(cmd) + "</code>"
	case e.toolName == "file_write":
		return "✍️ Writing " + escapeHTML(trunc(e.display, maxPathRunes))
	case e.toolName == "file_edit":
		return "✍️ Editing " + escapeHTML(trunc(e.display, maxPathRunes))
	case e.toolName == "compaction":
		// Compaction entries carry the remedy ("run /compress")
		// at the END of the message, so they get a wider cap
		// than tool summaries: truncating at 60 runes would cut
		// the remedy off a tripped-breaker entry. The card's
		// 4000-rune budget still caps the total.
		return "🗜 " + escapeHTML(trunc(e.display, 200))
	case e.toolName == "calculator":
		return "🧮 " + escapeHTML(trunc(e.display, maxSummaryRunes))
	case e.toolName == "web_search" || e.toolName == "web_fetch":
		return "🌐 " + escapeHTML(trunc(e.display, maxPathRunes))
	case strings.HasPrefix(e.toolName, "skill"):
		return "💾 " + escapeHTML(trunc(e.display, maxSummaryRunes))
	default:
		summary := trunc(e.display, maxSummaryRunes)
		if summary == "" {
			return "🔧 " + escapeHTML(e.toolName)
		}
		return "🔧 " + escapeHTML(e.toolName) + " " + escapeHTML(summary)
	}
}

// cardGroup is a run of identical consecutive entries, collapsed into
// one rendered block with a "(×N)" line, exactly like Orion Core.
type cardGroup struct {
	entry cardEntry
	count int
}

// groupEntries collapses identical consecutive entries. Two entries
// are identical when they render the same and share the same failure
// state; a failed call is never merged with a successful one.
func (c *TerminalCard) groupEntries() []cardGroup {
	var groups []cardGroup
	for _, e := range c.entries {
		if n := len(groups); n > 0 {
			last := &groups[n-1]
			if last.entry.toolName == e.toolName && last.entry.display == e.display && last.entry.failed == e.failed && last.entry.child == e.child {
				last.count++
				continue
			}
		}
		groups = append(groups, cardGroup{entry: e, count: 1})
	}
	return groups
}

// renderGroup renders one group: the entry, a " — failed" suffix when
// the call failed, and a "(×N)" line when N > 1.
func renderGroup(g cardGroup, maxDisplay int) string {
	s := renderEntry(g.entry, maxDisplay)
	if g.entry.child {
		s = "↳ " + s
	}
	if g.entry.failed {
		s += " — failed"
	}
	if g.count > 1 {
		s += fmt.Sprintf(" (×%d)", g.count)
	}
	return s
}

// header renders the card's first line: the bare header for an
// empty/compaction-only card, else header + counts (total tools,
// failed, subagent child calls) so a collapsed card still says how
// much work happened.
func (c *TerminalCard) header() string {
	tools, failed, child := 0, 0, 0
	for _, e := range c.entries {
		if e.toolName == "compaction" {
			continue
		}
		tools++
		if e.failed {
			failed++
		}
		if e.child {
			child++
		}
	}
	if tools == 0 {
		return cardHeader
	}
	h := fmt.Sprintf("%s · %d tools", cardHeader, tools)
	if failed > 0 {
		h += fmt.Sprintf(" · %d failed", failed)
	}
	if child > 0 {
		h += fmt.Sprintf(" · %d subagent", child)
	}
	return h
}

// IsEmpty reports whether the card has no entries yet.
func (c *TerminalCard) IsEmpty() bool { return len(c.entries) == 0 }

// Render returns the full card HTML. An empty card renders just the
// header. At most the last maxCardGroups tool groups show; older
// calls collapse into one "… N earlier tool calls" line under the
// counted header (card-UX fix). Output is also capped at 4000 runes
// (Telegram's limit is 4096): shown groups drop oldest-first into
// the earlier count, and a single entry that alone exceeds the
// budget gets its display text truncated further. Work is
// rune-based throughout, so multi-byte text is never split.
func (c *TerminalCard) Render() string {
	groups := c.groupEntries()
	earlier := 0
	if len(groups) > maxCardGroups {
		for _, g := range groups[:len(groups)-maxCardGroups] {
			earlier += g.count
		}
		groups = groups[len(groups)-maxCardGroups:]
	}
	renderAll := func(gs []cardGroup, earlier int, maxDisplay int) string {
		parts := make([]string, 0, len(gs)+2)
		parts = append(parts, c.header())
		if earlier > 0 {
			noun := "tool calls"
			if earlier == 1 {
				noun = "tool call"
			}
			parts = append(parts, fmt.Sprintf("… %d earlier %s", earlier, noun))
		}
		for _, g := range gs {
			parts = append(parts, renderGroup(g, maxDisplay))
		}
		return strings.Join(parts, "\n")
	}
	out := renderAll(groups, earlier, -1)
	// Drop the oldest shown groups until the card fits.
	for len([]rune(out)) > maxCardRunes && len(groups) > 1 {
		earlier += groups[0].count
		groups = groups[1:]
		out = renderAll(groups, earlier, -1)
	}
	// One group left and still over budget: shrink its display text.
	if len([]rune(out)) > maxCardRunes && len(groups) == 1 {
		// Binary-search the largest display length that fits.
		lo, hi := 0, len([]rune(groups[0].entry.display))
		for lo < hi {
			mid := (lo + hi + 1) / 2
			if len([]rune(renderAll(groups, earlier, mid))) <= maxCardRunes {
				lo = mid
			} else {
				hi = mid - 1
			}
		}
		out = renderAll(groups, earlier, lo)
	}
	return out
}
