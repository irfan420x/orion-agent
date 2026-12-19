package browserargs

import "testing"

// r652 gap3: chain action parse — strict steps, one origin.
func TestChain652Parse(t *testing.T) {
	a, err := Parse([]byte(`{"action":"chain","expect_origin":"https://www.spotify.com","steps":[{"click_text":"Account"},{"navigate_url":"https://www.spotify.com/account/subscription"},{"click_selector":"#cancel"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	if len(a.Steps652) != 3 || a.Steps652[0].Kind != "click_text" ||
		a.Steps652[1].Kind != "navigate_url" || a.Steps652[2].Target != "#cancel" {
		t.Fatalf("steps = %+v", a.Steps652)
	}
	bad := []string{
		`{"action":"chain","expect_origin":"https://www.spotify.com","steps":[{"click_text":"Account"}]}`,                                                                                                             // <2 legs
		`{"action":"chain","expect_origin":"https://www.spotify.com","steps":[{"click_text":"A"},{"click_text":"B"},{"click_text":"C"},{"click_text":"D"},{"click_text":"E"},{"click_text":"F"},{"click_text":"G"}]}`, // >6
		`{"action":"chain","expect_origin":"https://www.spotify.com","steps":[{"click_text":"A","click_selector":"#x"},{"click_text":"B"}]}`,                                                                          // two keys
		`{"action":"chain","expect_origin":"https://www.spotify.com","steps":[{"click_text":"A","click_text":"B"},{"click_text":"C"}]}`,                                                                               // dup key
		`{"action":"chain","expect_origin":"https://www.spotify.com","steps":[{"type_value":"x"},{"click_text":"B"}]}`,                                                                                                // unknown leg
		`{"action":"chain","expect_origin":"https://www.spotify.com","steps":[{"click_text":null},{"click_text":"B"}]}`,                                                                                               // null
		`{"action":"chain","expect_origin":"https://www.spotify.com","steps":[{"navigate_url":"https://evil.example/"},{"click_text":"B"}]}`,                                                                          // cross-origin nav
		`{"action":"chain","expect_origin":"https://www.spotify.com","steps":[{"navigate_url":"http://www.spotify.com/x"},{"click_text":"B"}]}`,                                                                       // http nav
		`{"action":"chain","expect_origin":"about:blank","steps":[{"click_text":"A"},{"click_text":"B"}]}`,                                                                                                            // blank origin
		`{"action":"chain","steps":[{"click_text":"A"},{"click_text":"B"}]}`,                                                                                                                                          // no origin
		`{"action":"click","text":"A","expect_origin":"https://www.spotify.com","steps":[{"click_text":"A"},{"click_text":"B"}]}`,                                                                                     // steps ride-along
		`{"action":"chain","expect_origin":"https://www.spotify.com","steps":"Account,Cancel"}`,                                                                                                                       // not array
	}
	for _, raw := range bad {
		if _, err := Parse([]byte(raw)); err == nil {
			t.Errorf("Parse(%s) ok, want refusal", raw)
		}
	}
}
