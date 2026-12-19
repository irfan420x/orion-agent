package tools

import (
	"fmt"
	"unicode/utf8"
)

// cronStoredIDCapError reports a stored job ID over the
// cancel/enable argument bound, or nil (cronidcap617). Every
// other stored cron field was already capped at load (prompt
// 2000, expression 512, timezone 64, provider 64, model 200) —
// the ID was checked only for empty/duplicate. Minted IDs are
// "cron_"+16 hex = 21 chars, and cron_cancel/cron_enable reject
// a job_id argument over cronMaxJobIDRunes (64) before any
// lookup, so a hand-edited job with a longer ID validated as
// live — firing and listed — yet could never be cancelled or
// disabled through the tools. Quarantining it at load makes it
// visible-but-inert like every other corrupt entry, and the
// counts-only reason never echoes the unbounded ID into
// cron_list output (the duplicate-id reason's %q would).
func cronStoredIDCapError(id string) error {
	if n := utf8.RuneCountInString(id); n > cronMaxJobIDRunes {
		return fmt.Errorf("job id is too long (%d runes, max %d)", n, cronMaxJobIDRunes)
	}
	return nil
}
