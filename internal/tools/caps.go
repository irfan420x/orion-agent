// Package tools — central tool-result size cap.
//
// Every tool result that reaches the model passes through
// Registry.Execute, which is the single choke point for output size:
// per-tool internal bounds (shell_exec 64 KiB capture, file_read
// 1 MiB, web_fetch 32 KiB raw-fetch default) and the smaller
// model-visible budgets below (web_fetch 32 KiB, file_read
// 32 KiB, shell_exec 16 KiB) bound memory while a tool runs, but
// only the registry cap bounds what the model actually sees,
// uniformly, for every tool —
// including tools added later. A result over the cap is truncated,
// never dropped and never an error, and the truncation is always
// marked with the omitted size so the model knows data was cut.
// Truncation keeps the head and the tail (P2-7): the ending of a
// long result — a command's final status line, a file's last
// lines, an error's conclusion — is usually the part that matters
// most, and head-only truncation silently discarded it.
package tools

import (
	"fmt"
	"strings"
	"unicode/utf8"
)

// DefaultMaxToolResultBytes is the default per-result cap: 256 KiB.
// It mirrors config.DefaultMaxToolResultBytes (keep the two in sync):
// an agent passes its configured cap per-execute
// (ExecuteResultWithCap, per-chat S5), and this value is what a
// registry enforces for agent-less callers (CLI, direct use) and
// for a non-positive per-execute cap. 256 KiB was the default web_fetch
// cap when this ceiling was chosen (web_fetch's own default is
// 32 KiB now), and it keeps one
// result at ~64K estimated tokens — large enough for real file and
// command output, small enough that a single result cannot exhaust
// a provider context window on its own.
const DefaultMaxToolResultBytes = 256 * 1024

// MaxToolResultBytes is the largest configured cap honoured,
// mirroring config's max_tool_result_bytes maximum (keep the two
// in sync). A larger value — only reachable by a caller bypassing
// config validation — is clamped to it instead of overflowing
// the per-tool scaling arithmetic in CapForTool.
const MaxToolResultBytes = 10 * 1024 * 1024

// clampConfiguredCap normalises a configured global cap:
// non-positive means the default, anything past
// MaxToolResultBytes clamps to it. CapForTool and
// Registry.SetMaxResultBytes both route through here so no
// caller can store or scale from an out-of-bounds value.
func clampConfiguredCap(configured int) int {
	if configured <= 0 {
		return DefaultMaxToolResultBytes
	}
	if configured > MaxToolResultBytes {
		return MaxToolResultBytes
	}
	return configured
}

// resultCapAware is implemented by tools whose own output
// self-bound scales with the registry cap (file_read's read
// budget, shell_exec's capture bound): the registry pushes the
// clamped registry-default cap into them on SetMaxResultBytes and
// on Register. Named residual (per-chat S5): this self-bound stays
// registry-global because tool instances are shared across chats —
// a per-execute cap bounds the model-visible result at the choke
// point, but a tool may pre-truncate at the global bound, and
// raising one agent's max_tool_result_bytes does not raise these
// self-bounds. A tool instance shared by several registries takes
// the cap of the most recent push.
// Implementations must be safe for concurrent use with Execute
// (an atomic store), since a cap push can land mid-call.
type resultCapAware interface {
	SetResultCapBytes(configured int)
}

// toolResultCaps are the per-tool model-visible output budgets
// (M-H6 budgeted retrieval). The uniform 256 KiB cap let one
// file_read/grep/shell result cost ~64K tokens; bulk-producing
// tools now get a budget sized to a useful answer (~4 bytes per
// token: 16 KiB ≈ 4K tokens), and the truncation notice plus the
// tools' own guidance (file_read ranges, grep refinement) tell
// the model how to get the specific part it still needs instead
// of re-dumping. Tools not listed (skill bodies, subagent
// results, small framework replies) keep the configured cap:
// their content is the point of the call, not bulk data.
var toolResultCaps = map[string]int{
	"file_read":    32 * 1024,
	"web_fetch":    32 * 1024,
	"grep":         16 * 1024,
	"shell_exec":   16 * 1024,
	"code_exec":    16 * 1024,
	"web_search":   16 * 1024,
	"browser":      16 * 1024,
	"glob":         8 * 1024,
	"file_list":    8 * 1024,
	"process_list": 8 * 1024,
	// Location results are short lists by construction (max 10
	// places, truncated fields); 8 KiB is the compact budget.
	"place_search":    8 * 1024,
	"place_nearby":    8 * 1024,
	"geocode":         8 * 1024,
	"reverse_geocode": 8 * 1024,
	"route":           8 * 1024,
	// Weather evidence is bounded by construction (<=16 daily
	// or <=72 hourly rows); 8 KiB is the compact budget.
	"weather": 8 * 1024,
}

// CapForTool returns the effective model-visible cap for one
// tool's result given the configured global cap. The configured
// cap is always a hard ceiling: a user-lowered global cap wins
// over every per-tool budget. A user-raised global cap scales
// per-tool budgets up proportionally (the escape hatch for an
// owner who wants bigger dumps), never past the global cap.
// A non-positive configured value means the default, matching
// TruncateToolResult and Registry.SetMaxResultBytes.
func CapForTool(name string, configured int) int {
	configured = clampConfiguredCap(configured)
	perTool, ok := toolResultCaps[name]
	if !ok {
		return configured
	}
	if configured > DefaultMaxToolResultBytes {
		// int64 arithmetic: exact at every configured value in
		// bounds, no divide-first precision loss, no overflow.
		perTool = int(int64(perTool) * int64(configured) / DefaultMaxToolResultBytes)
	}
	if perTool > configured {
		return configured
	}
	return perTool
}

// Truncation notice formats. The full notice states the omitted
// byte count and where it came from (the middle, between the kept
// head and tail), plus the kept head/tail sizes and the original
// total, so the model can judge how much it is missing. The short
// notice is for limits too small to carry the full text plus a
// useful amount of content; every real caller (config minimum
// 1 KiB, hooks 64 KiB) always gets the full notice.
const (
	truncNoticeFull  = "\n[truncated: omitted %d bytes from the middle; showing first %d bytes and last %d bytes of %d total bytes]\n"
	truncNoticeShort = "\n[truncated: omitted %d bytes]\n"
	// truncOmittedSummary is the deterministic extractive summary
	// appended after the full notice when the omitted middle is
	// line-structured (M-H6): exactly how many complete lines it
	// held (content wholly omitted), how many partial line
	// fragments the two cuts left in it (at least one content
	// byte omitted, the rest kept), and its line-break count —
	// a bare newline count is NOT a line count, so all three
	// numbers are stated as what they are. No model call. The
	// summary is gated on the omitted span's own line breaks
	// (minOmittedSummaryBreaks), never on the whole result's: a
	// result with many lines in its kept head/tail and one huge
	// line in the middle gets no summary.
	truncOmittedSummary = "[omitted summary: %d complete lines plus %d partial line fragments in the omitted middle (%d line breaks); narrow the search or read a specific range instead of re-reading the whole output]\n"
	// minOmittedSummaryBreaks is the least line structure the
	// omitted span itself must have for the summary to be worth
	// its bytes.
	minOmittedSummaryBreaks = 10
	// minTruncContent is the least kept content (head+tail) worth
	// carrying the full notice for; below it the short notice
	// leaves more room for actual result bytes.
	minTruncContent = 32
)

// TruncateToolResult cuts s to at most limit bytes in total —
// notice included — keeping the first 40% of the content budget
// and the last 60%, with an omitted-count notice between them, so
// the model sees both how the result starts and how it ends and
// knows exactly how much of the middle is missing. A result at or
// under the limit is returned unchanged (byte-identical, no
// notice). A non-positive limit means the default cap.
//
// Both cuts land on UTF-8 rune boundaries (a split rune is dropped
// whole, never half-emitted), and invalid UTF-8 in the kept head
// or tail (binary-ish output) is dropped, so the result is always
// valid UTF-8. The cuts are plain byte cuts, not line-snapped:
// snapping could discard far more than the budget on long-line or
// binary output and would blur the 40/60 split, while the notice
// already tells the model the middle is missing.
//
// A limit too small for even the short notice plus one content
// byte (never a real caller: config enforces >= 1 KiB) returns a
// sanitised head cut to the limit with no notice — staying within
// the limit and valid UTF-8 is the only promise that fits.
func TruncateToolResult(s string, limit int) string {
	if limit <= 0 {
		limit = DefaultMaxToolResultBytes
	}
	if len(s) <= limit {
		return s
	}
	// Reserve the notice budget up front, sized with the largest
	// numbers the notice can carry, so the finished result —
	// notice included — never exceeds the limit. The reserve can
	// overshoot the real notice by a few bytes when a count has
	// fewer digits than the maximum; that slack is the price of
	// a hard total bound without a fixed-point iteration.
	full := true
	reserve := len(fmt.Sprintf(truncNoticeFull, len(s), limit, limit, len(s)))
	// The extractive omitted summary may follow the full notice;
	// reserve its worst-case length up front the same way. Whether
	// it is actually emitted is decided below from the omitted
	// span alone; when it is not, the reserve is simply slack
	// under the limit, like the notice digit slack above.
	reserve += len(fmt.Sprintf(truncOmittedSummary, len(s), len(s), len(s)))
	if limit-reserve < minTruncContent {
		full = false
		reserve = len(fmt.Sprintf(truncNoticeShort, len(s)))
	}
	content := limit - reserve
	if content < 1 {
		return strings.ToValidUTF8(s[:limit], "")
	}
	headBudget := content * 2 / 5 // head 40%, tail the remaining 60%
	tailBudget := content - headBudget

	headEnd := headBudget
	for steps := 0; steps < 3 && headEnd > 0 && headEnd < len(s) && !utf8.RuneStart(s[headEnd]); steps++ {
		headEnd--
	}
	tailStart := len(s) - tailBudget
	for steps := 0; steps < 3 && tailStart < len(s) && !utf8.RuneStart(s[tailStart]); steps++ {
		tailStart++
	}
	head := strings.ToValidUTF8(s[:headEnd], "")
	tail := strings.ToValidUTF8(s[tailStart:], "")
	// Omitted is the exact middle span between the two cuts. For
	// valid UTF-8 input that is also len(s)-len(head)-len(tail);
	// binary-ish input additionally loses its invalid bytes inside
	// the kept head/tail to the sanitiser above.
	omitted := tailStart - headEnd
	if full {
		notice := fmt.Sprintf(truncNoticeFull, omitted, len(head), len(tail), len(s))
		if summary, ok := omittedLineSummary(s, headEnd, tailStart); ok {
			notice += summary
		}
		return head + notice + tail
	}
	return head + fmt.Sprintf(truncNoticeShort, omitted) + tail
}

// omittedLineSummary renders the extractive summary for the
// omitted span s[headEnd:tailStart], or reports false when the
// span itself has too little line structure to summarise
// (minOmittedSummaryBreaks) — the gate is the span, never the
// whole result. The counts follow the natural reading: breaks
// is the span's newline count; complete is the lines whose
// content lies wholly in the span; partial is the lines with
// at least one content byte in the span whose content is not
// wholly there. The boundary compositions matter: a span
// starting with a break whose line began in the kept head
// holds zero content bytes of that line, so it is neither
// complete nor a partial fragment; a span ending just before
// a break in the kept tail holds that line's whole content,
// so it is complete, not partial.
func omittedLineSummary(s string, headEnd, tailStart int) (string, bool) {
	span := s[headEnd:tailStart]
	breaks := strings.Count(span, "\n")
	if breaks < minOmittedSummaryBreaks {
		return "", false
	}
	// Every break in the span terminates a line whose content
	// lies wholly in the span, except a first break ending a
	// line begun in the kept head.
	complete := breaks
	partial := 0
	if headEnd > 0 && s[headEnd-1] != '\n' {
		complete--
		if span[0] != '\n' {
			partial++ // head fragment holds content bytes
		}
	}
	if !strings.HasSuffix(span, "\n") {
		// The final segment is a line begun inside the span
		// (breaks >= minOmittedSummaryBreaks). When the tail
		// starts with its terminating break — or the span runs
		// to the end of the input — its content is wholly
		// omitted: complete. Otherwise it continues into the
		// kept tail: a partial fragment.
		if tailStart >= len(s) || s[tailStart] == '\n' {
			complete++
		} else {
			partial++
		}
	}
	return fmt.Sprintf(truncOmittedSummary, complete, partial, breaks), true
}
