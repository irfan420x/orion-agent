package browserargs

import "testing"

// r648: accept_dialog carries only expect_origin + text (the
// dialog text the card shows); anything else is refused so no
// hidden field rides along.
func TestAcceptDialog648Parse(t *testing.T) {
	a, err := Parse([]byte(`{"action":"accept_dialog","expect_origin":"https://www.spotify.com","text":"Cancel your subscription?"}`))
	if err != nil {
		t.Fatalf("valid accept_dialog refused: %v", err)
	}
	if a.Action != "accept_dialog" || a.ExpectOrigin != "https://www.spotify.com" ||
		a.Text != "Cancel your subscription?" || !a.IsSession() {
		t.Fatalf("args = %+v", a)
	}
	for _, bad := range []string{
		`{"action":"accept_dialog","expect_origin":"https://www.spotify.com"}`,
		`{"action":"accept_dialog","text":"Cancel?"}`,
		`{"action":"accept_dialog","expect_origin":"about:blank","text":"Cancel?"}`,
		`{"action":"accept_dialog","expect_origin":"https://www.spotify.com","text":""}`,
		`{"action":"accept_dialog","expect_origin":"https://www.spotify.com","text":"Cancel?","selector":"#x"}`,
		`{"action":"accept_dialog","expect_origin":"https://www.spotify.com","text":"Cancel?","url":"https://www.spotify.com/"}`,
	} {
		if _, err := Parse([]byte(bad)); err == nil {
			t.Fatalf("invalid accept_dialog accepted: %s", bad)
		}
	}
}
