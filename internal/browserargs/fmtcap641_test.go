package browserargs

import "testing"

// fmtcap641 (Vega launchfmt625 residual): same invisible-format
// widening as launchargs, plus C1 parity (0x80-0x9f) in browser
// selector/text/value/url. ZWJ/ZWNJ/VS16 and LF/TAB value stay.
func TestParseRefusesInvisibleFormat641(t *testing.T) {
	for _, raw := range []string{
		`{"action":"click","text":"Go\u200bnow"}`,
		`{"action":"click","selector":"#a\u2060b"}`,
		`{"action":"type","selector":"#q","value":"a\u206ab","expect_origin":"https://example.com"}`,
		`{"action":"type","selector":"#q","value":"a\udb40\udc41b","expect_origin":"https://example.com"}`,
		`{"action":"navigate","url":"https://example.com/\ufff9"}`,
		`{"action":"click","text":"a\u009bb"}`, // C1 CSI parity
		`{"action":"type","selector":"#q","value":"a\u0085b","expect_origin":"https://example.com"}`,
		`{"action":"navigate","url":"https://example.com/\u009f"}`,
		`{"action":"scroll","selector":"#a\u180eb"}`,
		`{"action":"navigate","url":"https://example.com/","text":"Go\u034f"}`,
	} {
		if _, err := Parse([]byte(raw)); err == nil {
			t.Errorf("Parse(%s): want error", raw)
		}
	}
	for _, raw := range []string{
		`{"action":"click","text":"গান\u200dশোনো","expect_origin":"https://example.com"}`,
		`{"action":"type","selector":"#q","value":"line one\nline two\t❤️","expect_origin":"https://example.com"}`,
		`{"action":"navigate","url":"https://example.com/"}`,
	} {
		if _, err := Parse([]byte(raw)); err != nil {
			t.Errorf("Parse(%s): %v", raw, err)
		}
	}
}
