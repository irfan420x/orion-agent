package core

import (
	"fmt"
	"strings"

	"github.com/irfan/orion/internal/model"
	"github.com/irfan/orion/internal/security"
	"github.com/irfan/orion/internal/tools"
)

// Bounds for PartialSummary (card-UX fix round 1): the summary is
// delivered inside a wrapper message with a footer, so the total
// stays well under Telegram's 4096-rune limit, and the Tools-run
// line collapses instead of naming every distinct tool (200 names
// rendered 22,202 runes before the cap).
const (
	maxPartialSummaryRunes = 3000
	maxToolsRunNames       = 12
	maxToolsRunRunes       = 300
)

// PartialSummary renders the partial findings of a max-steps turn
// from its transcript (card-UX fix slice 4): the model's own
// interim conclusions, newest kept, plus which tools ran — so a
// step-budget stop still delivers what was found instead of a bare
// "max steps exceeded" that throws the whole turn's work away.
//
// It is deterministic extraction, never another provider call: a
// wrap-up model call would spend more tokens on a turn that just
// exhausted its budget, and could fail the same way. Assistant
// texts are the findings (preambles between tool batches); when the
// model never wrote any, the last tool results stand in, capped.
// Every piece gets the full display redaction
// (security.RedactDisplayText — secrets, credential paths,
// Authorization values of any scheme) and is rune-capped; tool
// names are bounded like every other echoed name. Returns "" when
// the transcript holds nothing worth delivering.
func (e *MaxStepsError) PartialSummary() string {
	if e == nil {
		return ""
	}
	return partialSummary(e.Transcript())
}

// partialSummary is the shared extraction behind the max-steps
// and per-turn-ceiling partial findings.
func partialSummary(msgs []model.Message) string {
	// Only the current turn: transcript carries full history, and
	// taking the last assistant texts across it dumped previous
	// turns answers on ceiling/max-steps stops (owner bug
	// 2026-12-17). Start after the last user message.
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].Role == "user" {
			msgs = msgs[i+1:]
			break
		}
	}
	var findings []string
	var toolResults []string
	toolCounts := map[string]int{}
	var toolOrder []string
	for _, m := range msgs {
		switch m.Role {
		case "assistant":
			// sentinelleak1345: protocol token scrubbed
			// at extraction, before any rune cap could
			// cut it into a recognisable partial.
			if text := strings.TrimSpace(scrubSentinel1345(m.Content)); text != "" {
				if n := len(findings); n == 0 || findings[n-1] != text {
					findings = append(findings, text)
				}
			}
			for _, tc := range m.ToolCalls {
				if toolCounts[tc.Name] == 0 {
					toolOrder = append(toolOrder, tc.Name)
				}
				toolCounts[tc.Name]++
			}
		case "tool":
			if text := strings.TrimSpace(stripExternalWrapper(scrubSentinel1345(m.Content))); text != "" {
				dup := false
				for _, prev := range toolResults {
					if prev == text {
						dup = true
						break
					}
				}
				if !dup {
					toolResults = append(toolResults, text)
				}
			}
		}
	}

	var parts []string
	if len(findings) > 0 {
		if len(findings) > 5 {
			findings = findings[len(findings)-5:]
		}
		for _, f := range findings {
			parts = append(parts, capRunes(security.RedactDisplayText(f), 700))
		}
	} else if len(toolResults) > 0 {
		if len(toolResults) > 3 {
			toolResults = toolResults[len(toolResults)-3:]
		}
		for _, r := range toolResults {
			parts = append(parts, "• "+capRunes(security.RedactDisplayText(r), 400))
		}
	}
	if len(toolOrder) > 0 {
		// Build the line incrementally so the "+N more"
		// collapse marker always survives the rune cap.
		var names []string
		lineLen := len("Tools run: ")
		more := 0
		for i, name := range toolOrder {
			bounded := tools.BoundEchoedName(security.RedactDisplayText(name))
			if toolCounts[name] > 1 {
				bounded = fmt.Sprintf("%s×%d", bounded, toolCounts[name])
			}
			extra := len([]rune(bounded)) + 2 // ", " separator
			if len(names) >= maxToolsRunNames || lineLen+extra > maxToolsRunRunes-16 {
				more = len(toolOrder) - i
				break
			}
			names = append(names, bounded)
			lineLen += extra
		}
		if more > 0 {
			names = append(names, fmt.Sprintf("+%d more", more))
		}
		parts = append(parts, capRunes("Tools run: "+strings.Join(names, ", "), maxToolsRunRunes))
	}
	// r452: verified Title header first, so preamble findings
	// and the total cap can never crowd it out (repeat FAIL
	// class: title in hand, deterministic delivery dropped it).
	// Skipped when a rendered part already carries it.
	if title := scrubSentinel1345(titleEvidence452(msgs)); title != "" &&
		!strings.Contains(strings.Join(parts, "\n"), title) {
		parts = append([]string{title}, parts...)
	}
	return scrubSentinel1345(capRunes(strings.Join(parts, "\n\n"), maxPartialSummaryRunes))
}

// capRunes truncates s to at most n runes, marking the cut.
// The ellipsis counts inside the budget: keeping n runes and
// appending it returned n+1 (a 3001-rune summary against the
// 3000 cap — card-UX fix round 2).
func capRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	if n <= 0 {
		return ""
	}
	return string(r[:n-1]) + "…"
}

// stripExternalWrapper removes the untrusted-data begin/end
// wrapper lines from a tool result before user delivery: the
// wrapper is model-facing protocol, never user content (live
// ceiling partial dumped it verbatim, 2026-12-29).
func stripExternalWrapper(s string) string {
	var keep []string
	for _, line := range strings.Split(s, "\n") {
		t := strings.TrimSpace(line)
		if strings.HasPrefix(t, "[begin external tool result") || t == "[end external tool result]" {
			continue
		}
		keep = append(keep, line)
	}
	return strings.Join(keep, "\n")
}
