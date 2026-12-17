package tools

// r353 lane B: download evidence for the intercept leg,
// closing the bididownload330 residual. Snapshot subscribes
// browsingContext.downloadWillBegin on the read-only leg
// (snapdownload347b, wiring restored snap2f352), but the
// intercept actions — navigate/click/type/scroll, the ones
// that can actually trigger a download (download link,
// Content-Disposition navigation, form-post response) — never
// subscribed it. A file could land in the operator's Downloads
// with the logged-in Firefox session while the result reported
// plain success with zero evidence.
//
// Now: the intercept leg best-effort subscribes the same event
// in a separate subscribe call, recorded in subscribedEvents
// before the call so teardown unsubscribes exactly what may
// exist; failure is recorded evidence, never fatal — an older
// Firefox refusing the unknown event must not regress the
// SSRF/dialog/auth/file-picker legs. The event records
// sanitized evidence (browserDownloadEvidence347b) drained
// beside dialog evidence. BiDi has no download-cancel command:
// evidence, not denial, and wording never claims the action
// caused it (subscribe is unscoped like the dialog/auth legs).
// Overflow drops evidence only — nothing is blocked, no
// verdict owed, no poison. Innocent result is byte-identical.
//
// Union with snap2f352 (snapshot-leg subscribe + same handler
// branch): keep ONE handleBiDiEvent download branch; the
// !intercept and intercept subscribes are mutually exclusive,
// so both legs compose with no double-subscribe. Hunk-level,
// never whole-file.

import "context"

// subscribeInterceptDownload353b best-effort subscribes the
// download event for intercept actions. See file comment.
func subscribeInterceptDownload353b(ctx context.Context, conn *bidiConn,
	call func(ctx context.Context, method string, params map[string]any) error) {
	conn.subscribedEvents = append(conn.subscribedEvents, bidiDownloadEvent347b)
	if err := call(ctx, "session.subscribe", map[string]any{
		"events": []string{bidiDownloadEvent347b},
	}); err != nil {
		conn.recordDialog319(" Download: download detection unavailable on this browser (subscribe failed; Firefox 144+ needed); a download during this action would land in your Downloads without further evidence.")
	}
}
