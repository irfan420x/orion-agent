package core

import (
	"strings"

	"github.com/irfan/orion/internal/model"
	"github.com/irfan/orion/internal/security"
)

// ProviderStepError (r448, Atlas 3bcc0485): a provider call failed
// terminally (failover exhausted or FailoverNone — HTTP 400 never
// fails over) AFTER the turn already executed tools, so evidence
// is in hand. The chain was correct and under budget (9,223
// tokens) yet the title the browser tool had already returned was
// discarded, because this path returned a bare wrapped error while
// TurnCeilingError/MaxStepsError carry a transcript and
// PartialSummary for exactly this delivery. Recurring class:
// reserve-final 400 (r409), nav-twice 400 (r400), 400/429 in
// Atlas 33c1536d — any terminal provider failure after tools ran
// threw the turn's work away.
//
// The fix is deterministic delivery, not request-shape guessing
// (the aggregator's exact 400 body is unverified) and not another
// provider call (could fail the same way, spends budget). Outcome
// honesty is unchanged: this is still an error, exit codes and
// stats stay failed; only the user message carries the findings.
// A provider failure with no tool evidence this turn keeps today's
// bare error exactly — nothing was found, nothing to deliver.
type ProviderStepError struct {
	// Err is the wrapped step error (cause chain preserved).
	Err error
	// Messages is the turn transcript at the failed step.
	Messages []model.Message
}

func (e *ProviderStepError) Error() string {
	if e == nil || e.Err == nil {
		return "core: provider call failed"
	}
	return e.Err.Error()
}

func (e *ProviderStepError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Err
}

// Transcript returns the turn's messages without the in-flight
// soft-budget notices, like MaxStepsError.Transcript.
func (e *ProviderStepError) Transcript() []model.Message {
	if e == nil {
		return nil
	}
	return model.StripReasoningContent(stripSoftBudgetNotices(e.Messages))
}

// PartialSummary renders the findings in hand: the shared
// extraction (assistant findings, else tool results, Tools-run
// line, full display redaction, rune caps) PLUS the latest tool
// result when the shared extraction dropped it. partialSummary
// prefers assistant texts and omits tool results entirely when a
// preamble exists — but the latest tool result is the evidence
// the final answer would have reported (e.g. the browser
// "Title: ..." line), so it is guaranteed present, redacted and
// capped the same way, never duplicated.
func (e *ProviderStepError) PartialSummary() string {
	if e == nil {
		return ""
	}
	msgs := e.Transcript()
	summary := partialSummary(msgs)
	// r452: verified Title header is guaranteed evidence even
	// when the latest result is about:blank or its head cap
	// would cut the Title line (shared partialSummary already
	// carries it; this keeps the guarantee if that changes).
	if title := scrubSentinel1345(titleEvidence452(msgs)); title != "" {
		if !strings.Contains(summary, title) {
			if summary == "" {
				summary = title
			} else {
				summary = capRunes(title+"\n\n"+summary, maxPartialSummaryRunes)
			}
		}
		return summary
	}
	latest := latestToolResult448(msgs)
	if latest == "" {
		return summary
	}
	// sentinelleak1345: scrub before the cap, as in
	// partialSummary extraction.
	evidence := "• " + capRunes(security.RedactDisplayText(scrubSentinel1345(latest)), 400)
	if strings.Contains(summary, evidence) {
		return summary
	}
	if summary == "" {
		return capRunes(evidence, maxPartialSummaryRunes)
	}
	return capRunes(summary+"\n\n"+evidence, maxPartialSummaryRunes)
}

// latestToolResult448 returns the newest non-empty tool result of
// the CURRENT turn (after the last user message), matching
// partialSummary's turn scoping so a previous turn's evidence is
// never re-delivered as this turn's findings.
func latestToolResult448(msgs []model.Message) string {
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].Role == "user" {
			msgs = msgs[i+1:]
			break
		}
	}
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].Role == "tool" {
			if text := strings.TrimSpace(msgs[i].Content); text != "" {
				return text
			}
		}
	}
	return ""
}

// providerStepError448 wraps a terminal provider-step error with
// the transcript when the turn holds tool evidence; otherwise it
// returns the bare error unchanged (innocent path).
func providerStepError448(perr error, messages []model.Message) error {
	// Strip injected notices first: the tool-free final notice is
	// a user-role message appended after the tool evidence, and
	// turn scoping would otherwise cut the evidence away.
	if latestToolResult448(stripSoftBudgetNotices(messages)) == "" {
		return perr
	}
	return &ProviderStepError{
		Err:      perr,
		Messages: model.StripReasoningContent(messages), // F30
	}
}

// titleEvidence452 (r452, Atlas f1b7591b repeat FAIL about:blank
// provider 400 title NOT verified): the newest verified Title:
// header from any tool result this turn, with its Page: line.
// r448 guaranteed only the latest result head-truncated to 400
// runes — a real chain verdict head pushes Title past that cap,
// and a later about:blank result superseded the title-bearing
// one. Deterministic extraction, newest-first, redacted+capped;
// "" when no title was ever verified (honest blank, no invention).
//
// r473 titleanchor473 (Vega 9584ada1 residual 1): the scan
// returned the first "Title:" line anywhere in a result, so a
// Title: line in page text — spoof above the real header, or
// text-only when the real title is absent — was delivered as
// verified. Real headers are emitted only in the header block
// (tools/browser.go shapeBrowserResult, browser_session.go
// snapshot): a Page:/Browser page: line, optional Origin:/
// HTTP status:/(error response) lines, then Title:. Anchor
// to that block: first Page line in the result, Title only
// within the next 3 lines with known header lines between.
// A result with no anchored title yields nothing and older
// results are still scanned (later about:blank keeps the
// earlier title); unanchored Title: is never evidence.
func titleEvidence452(msgs []model.Message) string {
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].Role == "user" {
			msgs = msgs[i+1:]
			break
		}
	}
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].Role != "tool" {
			continue
		}
		if evidence := anchoredTitle473(msgs[i].Content); evidence != "" {
			return "• " + capRunes(security.RedactDisplayText(evidence), 400)
		}
	}
	return ""
}

// anchoredTitle473 extracts "Page: ...\nTitle: ..." from one
// tool result's header block only (r473). "" when the result
// has no header block or its header carries no title.
func anchoredTitle473(content string) string {
	lines := strings.Split(content, "\n")
	for j, line := range lines {
		page := strings.TrimSpace(line)
		if !strings.HasPrefix(page, "Page:") && !strings.HasPrefix(page, "Browser page:") {
			continue
		}
		// First Page line is the header anchor; page text
		// below it (fake pairs included) is never scanned.
		for k := j + 1; k < len(lines) && k <= j+3; k++ {
			next := strings.TrimSpace(lines[k])
			if strings.HasPrefix(next, "Title:") {
				if strings.TrimSpace(next[len("Title:"):]) == "" {
					return ""
				}
				return page + "\n" + next
			}
			if strings.HasPrefix(next, "Origin:") ||
				strings.HasPrefix(next, "HTTP status:") ||
				strings.HasPrefix(next, "(error response") {
				continue
			}
			return ""
		}
		return ""
	}
	return ""
}
