package tools

// r867 penddate867: after a cancel the account page shows the
// FUTURE state with an effective date. verify PASS omits the
// snapshot dump (r690 standalone, r682 chain), so the pending
// date was dropped and the owner was told only "verified
// Free" while Premium remains until that date. The PASS
// verdict must carry the pending-change line as quoted page
// evidence; no pending line -> byte-identical verdict.

import (
	"strings"
	"testing"
)

func TestVerifyPendDate867(t *testing.T) {
	const origin = "https://www.spotify.com"
	head := "Page: https://www.spotify.com/account\nOrigin: " + origin + "\nTitle: Account\n\n"
	// Pending will-change line with date rides the PASS verdict.
	v, ok := verifyState650("Spotify Free", origin, head+
		"Your plan\nSpotify Premium\nYour plan will change to Spotify Free on 12 January 2027\n")
	if !ok || !strings.HasPrefix(v, "VERIFY PASS") ||
		!strings.Contains(v, "Pending change shown on page:") ||
		!strings.Contains(v, "12 January 2027") ||
		!strings.Contains(v, "current plan may remain until that date") {
		t.Fatalf("pending will-change verdict = %q ok=%v", v, ok)
	}
	// "Premium until <date>" form, split across snapshot lines.
	v, ok = verifyState650("Spotify Free", origin, head+
		"Subscription cancelled\nSpotify Free\nYou'll keep Premium until\n12 Jan 2027\n")
	if !ok || !strings.Contains(v, "12 Jan 2027") ||
		!strings.Contains(v, "Pending change shown on page:") {
		t.Fatalf("premium-until verdict = %q ok=%v", v, ok)
	}
	// Innocent: no pending line -> exact pre-867 verdict.
	v, ok = verifyState650("Spotify Free", origin, head+"Your plan\nSpotify Free\n")
	want := `VERIFY PASS: page on https://www.spotify.com shows "Spotify Free" (deterministic evidence match, not a model claim).`
	if !ok || v != want {
		t.Fatalf("plain PASS changed: %q ok=%v", v, ok)
	}
	// Pending text only in the Interactive elements section is
	// an affordance, never appended.
	v, ok = verifyState650("Spotify Free", origin, head+
		"Your plan\nSpotify Free\nInteractive elements:\n- button \"Premium until 12 January 2027\"\n")
	if !ok || strings.Contains(v, "Pending") {
		t.Fatalf("elements-section pending appended: %q ok=%v", v, ok)
	}
	// Pending marker without a date is not appended.
	v, ok = verifyState650("Spotify Free", origin, head+
		"Your plan\nSpotify Free\nYour plan will change to Spotify Free soon\n")
	if !ok || strings.Contains(v, "Pending") {
		t.Fatalf("dateless pending appended: %q ok=%v", v, ok)
	}
	// Pending text in the Title header is not body evidence.
	v, ok = verifyState650("Spotify Free", origin,
		"Page: https://www.spotify.com/account\nOrigin: "+origin+
			"\nTitle: Premium until 12 January 2027\n\nYour plan\nSpotify Free\n")
	if !ok || strings.Contains(v, "Pending") {
		t.Fatalf("header pending appended: %q ok=%v", v, ok)
	}
	// FAIL unchanged: no pending append (snapshot kept by the
	// caller for diagnosis).
	v, ok = verifyState650("Free", origin, head+"Your plan\nPremium only\nPremium until 12 January 2027\n")
	if ok || !strings.HasPrefix(v, "VERIFY FAIL") || strings.Contains(v, "Pending") {
		t.Fatalf("FAIL verdict = %q ok=%v", v, ok)
	}
}
