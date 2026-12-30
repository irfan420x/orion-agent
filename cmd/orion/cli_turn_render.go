//go:build !windows

package main

import (
	"errors"
	"fmt"
	"strings"

	"github.com/irfan/orion/internal/core"
	"github.com/irfan/orion/internal/messaging"
)

// renderCLITurn renders one CLI turn for the terminal: the reply
// plus the same tokens+cache footer Telegram appends
// (messaging.FormatFooter, format unchanged), so a CLI proof
// turn — e.g. launch Downloads and verify — carries its token
// count in the CLI output itself instead of only in the turn
// log. A graceful stop (per-turn ceiling, fail loop, max steps)
// renders its honest outcome — what stopped, partial findings
// when the stop carries them, and the footer — instead of
// vanishing into the bare error return; the caller still returns
// the error, so the exit code stays honest. Any other error
// renders "" and is reported by the caller exactly as before.
func renderCLITurn(reply string, stats *core.TurnStats, err error) string {
	reply = messaging.StripMarkdown(reply)
	footer := messaging.FormatFooter(stats)
	if err == nil {
		if footer == "" {
			return reply
		}
		if strings.TrimSpace(reply) == "" {
			return footer
		}
		return reply + "\n\n" + footer
	}
	var b strings.Builder
	var ceilErr *core.TurnCeilingError
	var loopErr *core.FailLoopError
	var maxErr *core.MaxStepsError
	var provErr *core.ProviderStepError
	switch {
	case errors.As(err, &ceilErr):
		fmt.Fprintf(&b, "⚠️ Turn stopped at the per-turn token ceiling (%d used, ceiling %d) before further spend. Say 'continue' to resume in a new turn.", ceilErr.Used, ceilErr.Ceiling)
		if summary := ceilErr.PartialSummary(); summary != "" {
			b.WriteString("\n\nPartial findings:\n" + summary)
		}
	case errors.As(err, &loopErr):
		fmt.Fprintf(&b, "⚠️ %v", loopErr)
	case errors.As(err, &maxErr):
		b.WriteString("⚠️ Turn stopped at max steps.")
		if summary := maxErr.PartialSummary(); summary != "" {
			b.WriteString("\n\nPartial findings:\n" + summary)
		}
	case errors.As(err, &provErr):
		b.WriteString("⚠️ Provider failed on the final step.")
		if summary := provErr.PartialSummary(); summary != "" {
			b.WriteString("\n\nPartial findings:\n" + summary)
		}
	default:
		return ""
	}
	if strings.TrimSpace(reply) != "" {
		b.WriteString("\n\n" + reply)
	}
	if footer != "" {
		b.WriteString("\n\n" + footer)
	}
	return b.String()
}
