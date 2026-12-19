package tools

import (
	"strings"
	"testing"
)

// r650 gap6: deterministic state-change assertion. The verdict
// is computed from page evidence by the pure core, never the
// model's claim; missing evidence fails closed.
func TestVerifyState650(t *testing.T) {
	snap := "Page: https://www.spotify.com/account\nOrigin: https://www.spotify.com\nTitle: Account\n\nYour plan\nSpotify Free\nManage your plan\n"
	v, ok := verifyState650("Spotify Free", "https://www.spotify.com", snap)
	if !ok || !strings.HasPrefix(v, "VERIFY PASS") ||
		!strings.Contains(v, "https://www.spotify.com") ||
		!strings.Contains(v, "Spotify Free") {
		t.Fatalf("pass verdict = %q ok=%v", v, ok)
	}
	// Case/whitespace normalisation: page renders line breaks.
	if _, ok := verifyState650("spotify   free", "https://www.spotify.com", snap); !ok {
		t.Fatal("normalised match refused")
	}
	// Absent state (still Premium) fails closed with the
	// do-not-claim instruction.
	v, ok = verifyState650("Spotify Free", "https://www.spotify.com",
		"Origin: https://www.spotify.com\n\nYour plan\nSpotify Premium\nRenews tomorrow\n")
	if ok || !strings.HasPrefix(v, "VERIFY FAIL") ||
		!strings.Contains(v, "NOT verified") ||
		!strings.Contains(v, "do not claim") {
		t.Fatalf("fail verdict = %q ok=%v", v, ok)
	}
	// Empty expected / empty evidence never pass.
	for _, tc := range [][2]string{{"", snap}, {"Free", ""}, {"  ", snap}} {
		if _, ok := verifyState650(tc[0], "https://www.spotify.com", tc[1]); ok {
			t.Fatalf("empty case passed: %q", tc)
		}
	}
	// Innocent: expected text in the Origin/Page header lines
	// alone must not pass — only page body evidence counts.
	headerOnly := "Page: https://www.spotify.com/free\nOrigin: https://www.spotify.com\nTitle: Free\n\nYour plan\nPremium\n"
	if _, ok := verifyState650("Free", "https://www.spotify.com", headerOnly); ok {
		t.Fatal("header-only match passed")
	}
}

// r658: Vega 0961ee71 false-PASS regressions. Snapshot origin
// must bind exactly to expect_origin, and the Interactive
// elements section is affordances, not state evidence.
func TestVerifyState650OriginElements658(t *testing.T) {
	const origin = "https://www.spotify.com"
	body := "\n\nYour plan\nSpotify Free\n"
	// Wrong-origin snapshot (redirect during settle) must FAIL
	// and must not leak the actual origin in the verdict.
	v, ok := verifyState650("Spotify Free", origin,
		"Page: https://evil.example/x\nOrigin: https://evil.example\nTitle: A"+body)
	if ok || !strings.HasPrefix(v, "VERIFY FAIL") ||
		strings.Contains(v, "evil.example") {
		t.Fatalf("wrong-origin verdict = %q ok=%v", v, ok)
	}
	// Missing Origin header fails closed.
	if _, ok := verifyState650("Spotify Free", origin,
		"Your plan\nSpotify Free\n"); ok {
		t.Fatal("missing-origin snapshot passed")
	}
	// Body-spoofed Origin line (after header block) cannot bind.
	if _, ok := verifyState650("Spotify Free", origin,
		"Origin: https://evil.example\n\nOrigin: "+origin+"\nSpotify Free\n"); ok {
		t.Fatal("body-spoofed origin passed")
	}
	// Real snapshot header shape (origin + hint suffix) passes.
	if _, ok := verifyState650("Spotify Free", origin,
		"Page: "+origin+"/account\nOrigin: "+origin+
			" (pass exactly this as expect_origin when clicking/typing/scrolling below)\nTitle: Account"+body); !ok {
		t.Fatal("real header shape refused")
	}
	// Elements-only evidence: href and label probes (Vega).
	elem := "Origin: " + origin + "\n\nYour plan\nSpotify Premium\n\n" +
		"Interactive elements (click by selector/text, type/scroll by selector):\n" +
		"- a \"Upgrade\" selector=#u href=https://www.spotify.com/free-trial\n" +
		"- button \"Switch to Spotify Free\" selector=#s\n"
	if _, ok := verifyState650("Free", origin, elem); ok {
		t.Fatal("elements href-only match passed")
	}
	if _, ok := verifyState650("Spotify Free", origin, elem); ok {
		t.Fatal("elements label-only match passed")
	}
	// Innocent: body state before elements still passes.
	if _, ok := verifyState650("Spotify Free", origin,
		"Origin: "+origin+body+"\nInteractive elements (click by selector/text, type/scroll by selector):\n- button \"Manage\" selector=#m\n"); !ok {
		t.Fatal("body match with elements section refused")
	}
}
