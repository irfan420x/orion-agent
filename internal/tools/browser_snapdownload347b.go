package tools

// r347 lane B: download evidence for the snapshot leg, closing
// the residual named in bididownload330 (pending: intercept
// actions subscribe browsingContext.downloadWillBegin;
// snapshot/scroll did not). Scroll joined the intercept actions
// in r345b, so snapshot is now the sole read-only action — and
// its evaluate+settle window still runs page timers/JS
// unintercepted (scrollintercept345b residual), which can
// trigger a Content-Disposition download into the operator's
// Downloads with the logged-in session while the result says
// "snapshot" with zero evidence a file landed.
//
// Now: the non-intercept leg best-effort subscribes
// browsingContext.downloadWillBegin (WebDriver BiDi; Firefox
// 144+) in a separate subscribe call, recorded in
// subscribedEvents before the call so teardown unsubscribes
// exactly what may exist; failure is recorded evidence, never
// fatal — an older Firefox refusing the unknown event must not
// regress the dialog/auth legs. The event records sanitized
// evidence drained beside dialog evidence. BiDi has no
// download-cancel command: evidence, not denial, and wording
// never claims the snapshot caused it (subscribe is unscoped
// like the dialog/auth legs; another tab's download in the
// window is still operator-relevant). Overflow drops evidence
// only — nothing is blocked, no verdict owed, no poison.
// Innocent snapshot result is byte-identical.
//
// Union with bididownload330 (intercept-leg subscribe + same
// handler branch): keep ONE handler branch, subscribes compose
// with no double-subscribe (330 intercept-only, this leg
// snapshot-only). Hunk-level, never whole-file.

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
)

const bidiDownloadEvent347b = "browsingContext.downloadWillBegin"

// browserDownloadEvidence347b formats one downloadWillBegin
// event. Malformed params still evidence: the event itself
// proves a download started, only the detail is unknown.
// Filename is page/server-controlled: de-controlled,
// quote-stripped, capped. URL goes through stripURLSecrets
// (query/fragment never echoed).
func browserDownloadEvidence347b(params json.RawMessage) string {
	var p struct {
		URL               string `json:"url"`
		SuggestedFilename string `json:"suggestedFilename"`
	}
	_ = json.Unmarshal(params, &p)
	name := sanitizeSessionField(strings.ReplaceAll(p.SuggestedFilename, `"`, "'"), 120)
	from := ""
	if u := stripURLSecrets(p.URL); u != "(non-http page)" && p.URL != "" {
		from = fmt.Sprintf(" from %s", u)
	}
	if name == "" {
		return fmt.Sprintf(" Download: a file started downloading in your Firefox%s — Orion did not cancel it; check your Downloads folder and delete it if you did not expect it.", from)
	}
	return fmt.Sprintf(" Download: %q started downloading in your Firefox%s — Orion did not cancel it; check your Downloads folder and delete it if you did not expect it.", name, from)
}

// subscribeSnapDownload347b best-effort subscribes the download
// event for the read-only (snapshot) leg. See file comment.
func subscribeSnapDownload347b(ctx context.Context, conn *bidiConn,
	call func(ctx context.Context, method string, params map[string]any) error) {
	conn.subscribedEvents = append(conn.subscribedEvents, bidiDownloadEvent347b)
	if err := call(ctx, "session.subscribe", map[string]any{
		"events": []string{bidiDownloadEvent347b},
	}); err != nil {
		conn.recordDialog319(" Download: download detection unavailable on this browser (subscribe failed; Firefox 144+ needed); a download during this snapshot would land in your Downloads without further evidence.")
	}
}
