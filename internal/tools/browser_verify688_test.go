package tools

import "testing"

// r688: Unicode dash compounds beyond hyphen/en/em dash.
// verifyDash686 knew only U+002D/U+2013/U+2014, so a compound
// joined by hyphen U+2010, non-breaking hyphen U+2011, figure
// dash U+2012, horizontal bar U+2015, minus U+2212, fullwidth
// hyphen-minus U+FF0D or soft hyphen U+00AD counted as the
// clean state word (deterministic false PASS). Fully spaced
// forms stay clean separators, and a spaced Unicode dash still
// resets clause negation like a spaced em dash.
func TestVerifyState688UnicodeDashCompounds(t *testing.T) {
	const origin = "https://www.spotify.com"
	snap := func(body string) string {
		return "Page: " + origin + "/account\nOrigin: " + origin +
			"\nTitle: Account\n\n" + body + "\n"
	}
	dashes := []string{"\u2010", "\u2011", "\u2012", "\u2015",
		"\u2212", "\uff0d", "\u00ad"}
	for _, d := range dashes {
		for _, body := range []string{
			"Your plan\nad" + d + "Free tier\n",
			"Your plan\nFree" + d + "trial active\n",
			"Your plan\nad" + d + " Free tier\n",
			"Your plan\nad " + d + "Free tier\n",
			"Your plan\nFree " + d + "trial active\n",
			"Your plan\nFree" + d + " trial active\n",
		} {
			if _, ok := verifyState650("Free", origin, snap(body)); ok {
				t.Errorf("compound %q PASSed, want FAIL", body)
			}
		}
		for _, body := range []string{
			"Your plan\nPremium " + d + " Free\n",
			"Your plan\nFree " + d + " manage plan\n",
			"Not Premium " + d + " Spotify Free\n",
		} {
			want := "Free"
			if body[:3] == "Not" {
				want = "Spotify Free"
			}
			if _, ok := verifyState650(want, origin, snap(body)); !ok {
				t.Errorf("spaced %q FAILed, want PASS", body)
			}
		}
		// Trailing answer negation across the dash.
		if _, ok := verifyState650("Spotify Free", origin,
			snap("Spotify Free "+d+" nope\nPremium renews\n")); ok {
			t.Errorf("answer-negation dash %q PASSed, want FAIL", d)
		}
	}
}
