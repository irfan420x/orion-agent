package browserargs

import "testing"

// r649: enter_code carries selector + expect_origin only. There is
// deliberately no value field: the model must never see the code.
func TestEnterCode649Parse(t *testing.T) {
	a, err := Parse([]byte(`{"action":"enter_code","selector":"input[autocomplete='one-time-code']","expect_origin":"https://accounts.spotify.com"}`))
	if err != nil {
		t.Fatalf("Parse enter_code: %v", err)
	}
	if a.Action != "enter_code" || a.Selector == "" || a.ExpectOrigin != "https://accounts.spotify.com" || a.Value != "" {
		t.Fatalf("args = %+v", a)
	}
	if !a.IsSession() {
		t.Fatal("enter_code must be a session action")
	}
	for _, bad := range []string{
		`{"action":"enter_code","selector":"#code","expect_origin":"https://example.com","value":"123456"}`,
		`{"action":"enter_code","expect_origin":"https://example.com"}`,
		`{"action":"enter_code","selector":"#code"}`,
		`{"action":"enter_code","selector":"","expect_origin":"https://example.com"}`,
		`{"action":"enter_code","selector":"#code","expect_origin":"about:blank"}`,
		`{"action":"enter_code","selector":"#code","expect_origin":"https://example.com","text":"Code"}`,
		`{"action":"enter_code","selector":"#code","expect_origin":"https://example.com","url":"https://example.com/"}`,
	} {
		if _, err := Parse([]byte(bad)); err == nil {
			t.Fatalf("Parse(%s) succeeded, want refusal", bad)
		}
	}
	// Innocent: normal type still parses with its value.
	if _, err := Parse([]byte(`{"action":"type","selector":"#q","value":"hello","expect_origin":"https://example.com"}`)); err != nil {
		t.Fatalf("normal type broke: %v", err)
	}
}
