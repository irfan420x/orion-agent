package tools

import "testing"

// r686: Vega verify676 residuals (cfbdc14f) — unicode-dash
// compounds, nah / clause-punctuated nope answer negation, and
// singular elements-header affordance false PASS; plus the
// header-sentence false refuse.
func TestVerifyState686VegaResiduals(t *testing.T) {
	const origin = "https://www.spotify.com"
	snap := func(body string) string {
		return "Page: " + origin + "/account\nOrigin: " + origin +
			"\nTitle: Account\n\n" + body + "\n"
	}
	bad := []struct{ want, body string }{
		{"Free", "Your plan\nad–Free tier\n"},
		{"Free", "Your plan\nad—Free tier\n"},
		{"Free", "Your plan\nad– Free tier\n"},
		{"Free", "Your plan\nad –Free tier\n"},
		{"Free", "Your plan\nFree–trial active\n"},
		{"Free", "Your plan\nFree—trial active\n"},
		{"Free", "Your plan\nFree –trial active\n"},
		{"Free", "Your plan\nFree– trial active\n"},
		{"Spotify Free", "Spotify Free? Nah\nPremium renews\n"},
		{"Spotify Free", "Spotify Free, nope\nPremium renews\n"},
		{"Spotify Free", "Spotify Free — nope\nPremium renews\n"},
		{"Spotify Free", "Spotify Free, nah\nPremium renews\n"},
		{"Spotify Free", "Your plan\nPremium\nInteractive element:\n- button \"Switch to Spotify Free\"\n"},
		{"Spotify Free", "Your plan\nPremium\ninteractive element (click by selector):\n- button \"Switch to Spotify Free\"\n"},
	}
	for i, tc := range bad {
		if _, ok := verifyState650(tc.want, origin, snap(tc.body)); ok {
			t.Errorf("bad[%d] %q in %q PASSed, want FAIL", i, tc.want, tc.body)
		}
	}
	good := []struct{ want, body string }{
		{"Free", "Your plan\nPremium — Free\n"},
		{"Free", "Your plan\nFree — manage plan\n"},
		{"Free", "Your plan\nFree - manage plan\n"},
		{"Spotify Free", "Spotify Free? Yes\nManage plan\n"},
		{"Spotify Free", "Spotify Free, no ads\nManage plan\n"},
		{"Spotify Free", "Interactive elements are listed below\nYour plan\nSpotify Free\n"},
		{"Spotify Free", "Your plan\nSpotify Free\nInteractive elements (click by selector/text, type/scroll by selector):\n- button \"Manage\"\n"},
	}
	for i, tc := range good {
		if _, ok := verifyState650(tc.want, origin, snap(tc.body)); !ok {
			t.Errorf("good[%d] %q in %q FAILed, want PASS", i, tc.want, tc.body)
		}
	}
}
