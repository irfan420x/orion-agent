package browserargs

import (
	"strings"
	"testing"
)

func TestParseTypeScroll(t *testing.T) {
	a, err := Parse([]byte(`{"action":"type","selector":"#q","value":"hello world","expect_origin":"https://example.com","wait_ms":0}`))
	if err != nil || a.Action != "type" || a.Selector != "#q" || a.Value != "hello world" ||
		a.ExpectOrigin != "https://example.com" || !a.IsSession() {
		t.Fatalf("type = %+v, %v", a, err)
	}
	// Empty value is a clear-field fill, allowed.
	if _, err = Parse([]byte(`{"action":"type","selector":"#q","value":"","expect_origin":"https://example.com"}`)); err != nil {
		t.Fatalf("type empty value: %v", err)
	}
	a, err = Parse([]byte(`{"action":" Scroll ","direction":" Down ","expect_origin":"https://example.com"}`))
	if err != nil || a.Action != "scroll" || a.Direction != "down" || a.Selector != "" || !a.IsSession() {
		t.Fatalf("scroll = %+v, %v", a, err)
	}
	a, err = Parse([]byte(`{"action":"scroll","selector":"#footer","expect_origin":"https://example.com"}`))
	if err != nil || a.Selector != "#footer" || a.Direction != "" {
		t.Fatalf("scroll selector = %+v, %v", a, err)
	}
}

func TestParseTypeScrollRejects(t *testing.T) {
	for _, raw := range []string{
		`{"action":"type","selector":"#q","value":"x"}`,                                      // no expect_origin
		`{"action":"type","value":"","expect_origin":"https://example.com"}`,                 // r432: clear needs selector (defsel value accepted)
		`{"action":"type","selector":"#q","expect_origin":"https://example.com"}`,            // no value
		`{"action":"type","selector":"","value":"x","expect_origin":"https://example.com"}`,  // empty selector
		`{"action":"type","selector":"#q","text":"x","expect_origin":"https://example.com"}`, // text is click's field
		`{"action":"type","selector":"#q","value":"` + strings.Repeat("a", MaxValueBytes+1) + `","expect_origin":"https://example.com"}`,
		"{\"action\":\"type\",\"selector\":\"#q\",\"value\":\"a\\u0001b\",\"expect_origin\":\"https://example.com\"}",
		`{"action":"scroll","expect_origin":"https://example.com"}`,                                    // neither direction nor selector
		`{"action":"scroll","direction":"left","expect_origin":"https://example.com"}`,                 // bad direction
		`{"action":"scroll","direction":"down","selector":"#x","expect_origin":"https://example.com"}`, // both
		`{"action":"scroll","direction":"down"}`,                                                       // no expect_origin
		`{"action":"scroll","direction":"down","value":"x","expect_origin":"https://example.com"}`,     // stray value
		`{"action":"click","selector":"#q","value":"x","expect_origin":"https://example.com"}`,         // value not click's
		`{"action":"snapshot","direction":"down"}`,                                                     // direction not snapshot's
	} {
		if a, err := Parse([]byte(raw)); err == nil {
			t.Errorf("Parse(%s) = %+v, want refusal", raw, a)
		}
	}
}
