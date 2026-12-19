package browserargs

import "testing"

// r650: verify carries only expect_origin + text (expected
// state); no selector/url/value can ride along.
func TestVerify650Parse(t *testing.T) {
	a, err := Parse([]byte(`{"action":"verify","expect_origin":"https://www.spotify.com","text":"Spotify Free"}`))
	if err != nil {
		t.Fatalf("valid verify refused: %v", err)
	}
	if a.Action != "verify" || a.ExpectOrigin != "https://www.spotify.com" ||
		a.Text != "Spotify Free" || !a.IsSession() {
		t.Fatalf("args = %+v", a)
	}
	for _, bad := range []string{
		`{"action":"verify","expect_origin":"https://www.spotify.com"}`,
		`{"action":"verify","text":"Free"}`,
		`{"action":"verify","expect_origin":"about:blank","text":"Free"}`,
		`{"action":"verify","expect_origin":"https://www.spotify.com","text":""}`,
		`{"action":"verify","expect_origin":"https://www.spotify.com","text":"   "}`,
		`{"action":"verify","expect_origin":"https://www.spotify.com","text":"\u00a0"}`,
		`{"action":"verify","expect_origin":"https://www.spotify.com","text":"Free","selector":"#x"}`,
		`{"action":"verify","expect_origin":"https://www.spotify.com","text":"Free","value":"x"}`,
	} {
		if _, err := Parse([]byte(bad)); err == nil {
			t.Fatalf("invalid verify accepted: %s", bad)
		}
	}
}
