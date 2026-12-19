package browserargs

import "testing"

// r682: assert_text is a chain leg only in last position.
func TestChainVerify682Parse(t *testing.T) {
	a, err := Parse([]byte(`{"action":"chain","expect_origin":"https://www.spotify.com","steps":[{"click_text":"Account"},{"click_text":"Cancel"},{"assert_text":"Spotify Free"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	if len(a.Steps652) != 3 || a.Steps652[2].Kind != "assert_text" || a.Steps652[2].Target != "Spotify Free" {
		t.Fatalf("steps = %+v", a.Steps652)
	}
	bad := []string{
		`{"action":"chain","expect_origin":"https://www.spotify.com","steps":[{"assert_text":"Free"},{"click_text":"Cancel"}]}`,                   // verify not last
		`{"action":"chain","expect_origin":"https://www.spotify.com","steps":[{"click_text":"A"},{"assert_text":"Free"},{"assert_text":"Free"}]}`, // two verifies
		`{"action":"chain","expect_origin":"https://www.spotify.com","steps":[{"click_text":"A"},{"assert_text":"  "}]}`,                          // empty phrase
		`{"action":"chain","expect_origin":"https://www.spotify.com","steps":[{"assert_text":"Free"}]}`,                                           // single leg
	}
	for _, raw := range bad {
		if _, err := Parse([]byte(raw)); err == nil {
			t.Errorf("Parse(%s) ok, want refusal", raw)
		}
	}
}
