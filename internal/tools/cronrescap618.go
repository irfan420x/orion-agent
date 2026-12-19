package tools

import "unicode/utf8"

// cronMaxLastResultRunes bounds a job's stored LastResult
// (cronrescap618). Every other stored cron field was already
// capped (prompt 2000 runes, expression 512, timezone 64,
// provider 64, model 200, job id 64) — LastResult was not.
// Outcome errors are built as "error: %v" with the runner
// error verbatim, so a huge provider/tool error was stored
// whole in cron.json (secret-redacted only), re-saved on
// every outcome, and echoed unbounded in cron_list and
// /cron watch output. The longest built-in outcome text is
// ~200 runes (the claimed/expired/skipped sentences), so 512
// truncates only error echoes, never a built-in outcome.
const cronMaxLastResultRunes = 512

// cronLastResultTruncMarker replaces the cut tail so a reader
// can tell the stored text was shortened, not complete.
const cronLastResultTruncMarker = "…[truncated]"

// capCronLastResult truncates s to cronMaxLastResultRunes
// runes, rune-safe, keeping the head: outcome prefixes
// ("error:", "disabled after N…", the budget-exceeded
// marker oriond prefix-checks) survive. Pure core, no OS
// calls (Windows-ready). Truncation, never quarantine:
// LastResult is diagnostic only, so a valid job must not
// stop firing over its last error text.
func capCronLastResult(s string) string {
	if utf8.RuneCountInString(s) <= cronMaxLastResultRunes {
		return s
	}
	keep := cronMaxLastResultRunes - utf8.RuneCountInString(cronLastResultTruncMarker)
	n := 0
	for i := range s {
		if n == keep {
			return s[:i] + cronLastResultTruncMarker
		}
		n++
	}
	return s
}
