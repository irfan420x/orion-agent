package launchargs

import "testing"

// launchfmt625: bidi/format runes and C1 controls in target/args must
// be refused at Parse, like browserargs.hasAmbiguousFormat — the
// approval card space-maps them while the executed argv would keep
// the raw bytes, so card text != executed bytes. ZWJ/ZWNJ and ordinary
// script text stay allowed (emoji/script shaping in file targets).
func TestParseRefusesAmbiguousFormat625(t *testing.T) {
	for _, raw := range []string{
		`{"target":"fire\u202efox"}`,
		`{"target":"\u202aapp"}`,
		`{"target":"app\u2066x\u2069"}`,
		`{"target":"a\u200eb"}`,
		`{"target":"a\u200fb"}`,
		`{"target":"a\u061cb"}`,
		`{"target":"a\u2028b"}`,
		`{"target":"a\u2029b"}`,
		`{"target":"\ufeffapp"}`,
		`{"target":"a\u00adb"}`,
		`{"target":"a\u0085b"}`,
		`{"target":"a\u009fb"}`,
		`{"target":"firefox","args":["--x\u202ey"]}`,
		`{"target":"firefox","args":["ok","\u2067x"]}`,
		`{"target":"https://example.com/\u202e","kind":"url"}`,
	} {
		if _, err := Parse([]byte(raw)); err == nil {
			t.Errorf("Parse(%s): want error", raw)
		}
	}
	for _, raw := range []string{
		`{"target":"firefox","args":["গান.mp3"]}`,
		`{"target":"a\u200db"}`, // ZWJ allowed
		`{"target":"a\u200cb"}`, // ZWNJ allowed
		`{"target":"my app","kind":"app"}`,
	} {
		if _, err := Parse([]byte(raw)); err != nil {
			t.Errorf("Parse(%s): %v", raw, err)
		}
	}
}
