package launchargs

import "testing"

// fmtcap641 (Vega launchfmt625 residual): invisible format runes
// outside the 625 set must also be refused in target/args/url —
// the approval card renders them invisibly, so card bytes can
// differ from executed argv bytes. ZWJ/ZWNJ/VS16 stay allowed.
func TestParseRefusesInvisibleFormat641(t *testing.T) {
	for _, raw := range []string{
		`{"target":"fire\u200bfox"}`,  // ZWSP
		`{"target":"a\u2060b"}`,       // word joiner
		`{"target":"a\u206ab"}`,       // deprecated format
		`{"target":"a\u206fb"}`,       // deprecated format end
		`{"target":"a\u180eb"}`,       // Mongolian vowel separator
		`{"target":"a\udb40\udc41b"}`, // tag A U+E0041
		`{"target":"a\udb40\udc20b"}`, // tag space U+E0020
		`{"target":"a\ufff9b"}`,       // interlinear annotation
		`{"target":"a\ufffbb"}`,       // interlinear end
		`{"target":"a\u034fb"}`,       // combining grapheme joiner
		`{"target":"a\u115fb"}`,       // Hangul filler
		`{"target":"a\u1160b"}`,       // Hangul filler mate
		`{"target":"a\u17b4b"}`,       // Khmer inherent
		`{"target":"a\u17b5b"}`,       // Khmer inherent mate
		`{"target":"firefox","args":["--x\u200by"]}`,
		`{"target":"https://example.com/\u200b","kind":"url"}`,
	} {
		if _, err := Parse([]byte(raw)); err == nil {
			t.Errorf("Parse(%s): want error", raw)
		}
	}
	for _, raw := range []string{
		`{"target":"a\u200db"}`,                             // ZWJ
		`{"target":"a\u200cb"}`,                             // ZWNJ
		`{"target":"❤️ song.mp3","kind":"file"}`,            // emoji + VS16
		`{"target":"firefox","args":["গান.mp3","e\u0301"]}`, // Bengali + combining
	} {
		if _, err := Parse([]byte(raw)); err != nil {
			t.Errorf("Parse(%s): %v", raw, err)
		}
	}
}
