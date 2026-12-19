package tools

import (
	"fmt"
	"unicode/utf8"
)

// cronMaxExpressionRunes bounds a cron expression
// (cronexprcap616). Every other stored cron field was already
// capped (prompt 2000 runes, timezone 64, provider 64, model
// 200, job id 64) — the expression was not, so a valid duplicate
// list ("0,0,0,...") of any size parsed, was stored verbatim in
// cron.json, and was re-parsed on every validateCronJobs load
// (scheduler tick scan), at claim/fire, and in cron_list. The
// longest distinct-value explicit spelling of all five fields
// is 358 chars (minute list 169 + hour 61 + dom 83 + month 26 +
// dow 15 + 4 spaces), so 512 rejects only duplicate/padding
// waste, never a real schedule.
const cronMaxExpressionRunes = 512

// cronExpressionCapError reports an overlong expression, or nil.
// The error names the counts only — echoing the expression (the
// %q in the other parse errors) would copy the unbounded string
// into tool results and logs, defeating the cap.
func cronExpressionCapError(expr string) error {
	if n := utf8.RuneCountInString(expr); n > cronMaxExpressionRunes {
		return fmt.Errorf("cron expression is too long (%d runes, max %d): use ranges/steps instead of listing duplicate values", n, cronMaxExpressionRunes)
	}
	return nil
}
