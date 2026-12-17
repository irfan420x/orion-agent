package tools

// r323b: web_fetch charset decoding. Execute used to treat every
// body as UTF-8: a windows-1252/iso-8859-1 page (still common on
// legacy sites) reached the model as invalid UTF-8/mojibake, and a
// declared utf-16 page was rejected as "binary data" by the NUL
// fallback in detectBinaryKind. Stdlib only (no x/text, matching
// web_parse.go's pattern): the single-byte WHATWG windows-1252
// mapping and utf-16 via unicode/utf16 cover the declared charsets
// seen in the wild that stdlib can do exactly. Unknown multibyte
// charsets (shift_jis, gbk, ...) return the body unchanged — no
// regression, an honest limit rather than a guessed decode.

import (
	"bytes"
	"mime"
	"regexp"
	"strings"
	"unicode/utf16"
	"unicode/utf8"
)

// cp1252High maps bytes 0x80-0x9F per WHATWG windows-1252.
// Undefined slots (0x81, 0x8D, 0x8F, 0x90, 0x9D) map to the C1
// codepoint itself, as browsers do.
var cp1252High = [32]rune{
	0x20AC, 0x0081, 0x201A, 0x0192, 0x201E, 0x2026, 0x2020, 0x2021,
	0x02C6, 0x2030, 0x0160, 0x2039, 0x0152, 0x008D, 0x017D, 0x008F,
	0x0090, 0x2018, 0x2019, 0x201C, 0x201D, 0x2022, 0x2013, 0x2014,
	0x02DC, 0x2122, 0x0161, 0x203A, 0x0153, 0x009D, 0x017E, 0x0178,
}

var metaCharsetRe = regexp.MustCompile(`(?i)<meta[^>]+charset\s*=\s*["']?\s*([a-zA-Z0-9._-]+)`)

// fetchCharset returns the normalised declared charset: the
// Content-Type parameter wins; for HTML with none, a <meta
// charset> in the first 1024 bytes is sniffed (browser behaviour).
func fetchCharset(body []byte, contentType string) string {
	if _, params, err := mime.ParseMediaType(contentType); err == nil {
		if cs := strings.ToLower(strings.TrimSpace(params["charset"])); cs != "" {
			return cs
		}
	}
	if strings.Contains(strings.ToLower(contentType), "html") || len(bytes.TrimSpace(body)) > 0 && bytes.TrimSpace(body)[0] == '<' {
		head := body
		if len(head) > 1024 {
			head = head[:1024]
		}
		if m := metaCharsetRe.FindSubmatch(head); m != nil {
			return strings.ToLower(string(m[1]))
		}
	}
	return ""
}

func isUTF16Charset(cs string) bool {
	switch cs {
	case "utf-16", "utf-16le", "utf-16be", "unicode":
		return true
	}
	return false
}

// decodeUTF16Fetch decodes body when it is declared utf-16 or
// carries a UTF-16 BOM; ok=false leaves the caller on the raw
// bytes (so binary detection is unchanged for everything else).
// This must run BEFORE detectBinaryKind: utf-16 text contains
// NULs, which the binary fallback would otherwise reject.
func decodeUTF16Fetch(body []byte, contentType string) ([]byte, bool) {
	cs := fetchCharset(body, contentType)
	bigEndian := cs == "utf-16be"
	declared := isUTF16Charset(cs)
	rest := body
	switch {
	case bytes.HasPrefix(body, []byte{0xff, 0xfe}):
		bigEndian, declared, rest = false, true, body[2:]
	case bytes.HasPrefix(body, []byte{0xfe, 0xff}):
		bigEndian, declared, rest = true, true, body[2:]
	}
	if !declared {
		return body, false
	}
	u16 := make([]uint16, 0, len(rest)/2)
	for i := 0; i+1 < len(rest); i += 2 {
		if bigEndian {
			u16 = append(u16, uint16(rest[i])<<8|uint16(rest[i+1]))
		} else {
			u16 = append(u16, uint16(rest[i+1])<<8|uint16(rest[i]))
		}
	}
	return []byte(string(utf16.Decode(u16))), true
}

// decodeFetchCharset transcodes a fetched body to UTF-8 per its
// declared charset. utf-16 is handled here too (Execute skips this
// after decodeUTF16Fetch already decoded); single-byte labels decode as
// WHATWG windows-1252 (browsers decode the iso-8859-1 label that
// way, so 0x93 is a curly quote, not a C1 control). UTF-8/ASCII
// pass through with a UTF-8 BOM stripped; unknown charsets pass
// through unchanged.
func decodeFetchCharset(body []byte, contentType string) []byte {
	if decoded, ok := decodeUTF16Fetch(body, contentType); ok {
		return decoded
	}
	body = bytes.TrimPrefix(body, []byte{0xef, 0xbb, 0xbf})
	switch fetchCharset(body, contentType) {
	case "windows-1252", "cp1252", "iso-8859-1", "iso8859-1", "iso88591",
		"latin1", "latin-1", "us-ascii", "ascii":
		// ASCII is a cp1252 subset; a body labelled ascii with
		// high bytes is really cp1252 in practice.
		if utf8.Valid(body) && isPureASCII(body) {
			return body
		}
		var sb strings.Builder
		sb.Grow(len(body))
		for _, b := range body {
			switch {
			case b < 0x80 || b >= 0xa0:
				sb.WriteRune(rune(b))
			default:
				sb.WriteRune(cp1252High[b-0x80])
			}
		}
		return []byte(sb.String())
	}
	return body
}

func isPureASCII(body []byte) bool {
	for _, b := range body {
		if b >= 0x80 {
			return false
		}
	}
	return true
}
