package tools

// r334 lane A: CDP download-deny fail-closed on the extract path,
// closing the "download-deny" residual named in
// browser_bidiauth329.go (Firefox leg is bididownload330).
//
// Before: drivePage discarded the result of
// Browser.setDownloadBehavior {behavior:deny} (`_, _ =`) while
// every sibling enable (Page/Inspector/Fetch/Target) failed
// closed. The CDP client here is connected to the PAGE target
// WebSocket (pageTargetWSURL); the Browser domain is
// browser-target scoped, so on Chromium builds that refuse it
// on a page session the deny silently never landed — a page
// could trigger downloads into the profile directory during
// extraction, with zero evidence, contradicting the
// "downloads are never wanted from an extraction tool"
// invariant. No test covered the call.
//
// Now: Browser.setDownloadBehavior first (innocent path is the
// identical single call); on refusal fall back to the
// page-scoped Page.setDownloadBehavior; both refused fails
// closed before Page.navigate, like every sibling enable.
// Error text carries method names + the CDP error only — no
// URL, no page content (go-security-audit).
// Residuals: a download already in flight before connect,
// Browser.downloadWillBegin evidence (needs browser-target
// events), live Chromium proof UNVERIFIED (no browser in VM).

import (
	"context"
	"fmt"
)

type cdpCall334 func(ctx context.Context, method string, params map[string]any) error

func denyCDPDownloads334(ctx context.Context, call cdpCall334) error {
	params := map[string]any{"behavior": "deny"}
	if err := call(ctx, "Browser.setDownloadBehavior", params); err == nil {
		return nil
	} else if err2 := call(ctx, "Page.setDownloadBehavior", params); err2 != nil {
		return fmt.Errorf("CDP download deny refused (Browser.setDownloadBehavior: %v; Page.setDownloadBehavior: %v); refusing to navigate with downloads allowed", err, err2)
	}
	return nil
}
