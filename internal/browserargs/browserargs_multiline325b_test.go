package browserargs

// r325b: multi-line type value. hasControl refused every rune
// <0x20 in the type value, so filling a textarea with more than
// one line (or tabbed text) was impossible and no fallback
// existed (a second type replaces, never appends). LF and TAB
// are now allowed in the value only — the approval card renders
// them %q-escaped, exactly — while CR and every other control
// stay refused, so card bytes == executed bytes.

import "testing"

func TestParseTypeMultiline325b(t *testing.T) {
	a, err := Parse([]byte(`{"action":"type","selector":"#msg","value":"line one\nline two\tindented\n","expect_origin":"https://example.com"}`))
	if err != nil {
		t.Fatalf("multi-line type value refused: %v", err)
	}
	if a.Value != "line one\nline two\tindented\n" {
		t.Fatalf("value = %q, want exact bytes preserved", a.Value)
	}
	for _, raw := range []string{
		`{"action":"type","selector":"#msg","value":"a\r\nb","expect_origin":"https://example.com"}`, // CR refused, use LF
		`{"action":"type","selector":"#msg","value":"a\rb","expect_origin":"https://example.com"}`,
		"{\"action\":\"type\",\"selector\":\"#msg\",\"value\":\"a\\u000bb\",\"expect_origin\":\"https://example.com\"}", // VT
		"{\"action\":\"type\",\"selector\":\"#msg\",\"value\":\"a\\u001bb\",\"expect_origin\":\"https://example.com\"}", // ESC
		`{"action":"type","selector":"#q\n#x","value":"v","expect_origin":"https://example.com"}`,                       // selector unchanged
		`{"action":"click","text":"a\nb","expect_origin":"https://example.com"}`,                                        // click text unchanged
	} {
		if a, err := Parse([]byte(raw)); err == nil {
			t.Errorf("Parse(%s) = %+v, want refusal", raw, a)
		}
	}
}
