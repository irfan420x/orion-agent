package tools

import (
	"context"
	"strings"
	"testing"
	"unicode/utf16"
	"unicode/utf8"
)

// r323b: web_fetch must decode the declared charset instead of
// treating every body as UTF-8 (cp1252 mojibake / utf-16 rejected
// as binary). Seam: webFetchTool.Execute + decodeFetchCharset.

func TestDecodeFetchCharsetWindows1252(t *testing.T) {
	// “Café £5 €” in windows-1252 bytes.
	body := []byte{0x93, 'C', 'a', 'f', 0xe9, ' ', 0xa3, '5', ' ', 0x80, 0x94}
	got := string(decodeFetchCharset(body, "text/html; charset=windows-1252"))
	want := "\u201cCaf\u00e9 \u00a35 \u20ac\u201d"
	if got != want {
		t.Errorf("cp1252 decode = %q, want %q", got, want)
	}
	if !utf8.ValidString(got) {
		t.Errorf("cp1252 decode not valid UTF-8: %q", got)
	}
}

func TestDecodeFetchCharsetLatin1LabelIsCp1252(t *testing.T) {
	// WHATWG: the iso-8859-1 label decodes as windows-1252 in
	// browsers, so 0x93 is a curly quote, not a C1 control.
	got := string(decodeFetchCharset([]byte{0x93, 'x', 0x94}, "text/plain; charset=ISO-8859-1"))
	if got != "\u201cx\u201d" {
		t.Errorf("latin1 label decode = %q, want curly quotes", got)
	}
}

func TestDecodeFetchCharsetMetaSniff(t *testing.T) {
	body := append([]byte(`<html><head><meta charset="windows-1252"></head><body>Caf`), 0xe9)
	body = append(body, []byte(`</body></html>`)...)
	got := string(decodeFetchCharset(body, "text/html"))
	if !strings.Contains(got, "Caf\u00e9") {
		t.Errorf("meta-sniff decode = %q, want Café", got)
	}
}

func TestDecodeFetchCharsetUTF16(t *testing.T) {
	runes := utf16.Encode([]rune("<html><body>héllo</body></html>"))
	body := []byte{0xff, 0xfe}
	for _, u := range runes {
		body = append(body, byte(u), byte(u>>8))
	}
	got := string(decodeFetchCharset(body, "text/html; charset=utf-16"))
	if got != "<html><body>héllo</body></html>" {
		t.Errorf("utf16 decode = %q", got)
	}
	// BOM alone (no header charset) also decodes.
	if got := string(decodeFetchCharset(body, "text/html")); !strings.Contains(got, "héllo") {
		t.Errorf("utf16 BOM-only decode = %q", got)
	}
}

func TestDecodeFetchCharsetUnchangedCases(t *testing.T) {
	utf8Body := []byte("héllo")
	if got := decodeFetchCharset(utf8Body, "text/html; charset=utf-8"); string(got) != "héllo" {
		t.Errorf("utf8 changed: %q", got)
	}
	// Unknown multibyte charset: unchanged, no regression.
	sjis := []byte{0x82, 0xa0}
	if got := decodeFetchCharset(sjis, "text/html; charset=shift_jis"); string(got) != string(sjis) {
		t.Errorf("unknown charset changed bytes: %q", got)
	}
	// UTF-8 BOM stripped.
	if got := decodeFetchCharset([]byte{0xef, 0xbb, 0xbf, 'x'}, "text/plain"); string(got) != "x" {
		t.Errorf("utf8 BOM not stripped: %q", got)
	}
}

func TestWebFetchWindows1252Page(t *testing.T) {
	body := append([]byte("<html><body><p>Caf"), 0xe9)
	body = append(body, []byte(" price ")...)
	body = append(body, 0xa3, '5', 0x80)
	body = append(body, []byte("</p></body></html>")...)
	srv := webFetchTestServer(t, "text/html; charset=windows-1252", body)
	f := &webFetchTool{}
	out, err := f.Execute(context.Background(), mustJSON(t, map[string]any{"url": srv.URL}))
	if err != nil {
		t.Fatalf("cp1252 fetch: %v", err)
	}
	if !strings.Contains(out, "Caf\u00e9") || !strings.Contains(out, "\u00a35\u20ac") {
		t.Errorf("cp1252 fetch out = %q, want Café £5€", out)
	}
	if !utf8.ValidString(out) {
		t.Errorf("cp1252 fetch out not valid UTF-8: %q", out)
	}
}

func TestWebFetchUTF16PageNotBinary(t *testing.T) {
	runes := utf16.Encode([]rune("<html><body><p>héllo utf16</p></body></html>"))
	body := []byte{0xff, 0xfe}
	for _, u := range runes {
		body = append(body, byte(u), byte(u>>8))
	}
	srv := webFetchTestServer(t, "text/html; charset=utf-16", body)
	f := &webFetchTool{}
	out, err := f.Execute(context.Background(), mustJSON(t, map[string]any{"url": srv.URL}))
	if err != nil {
		t.Fatalf("utf16 fetch rejected: %v", err)
	}
	if !strings.Contains(out, "héllo utf16") {
		t.Errorf("utf16 fetch out = %q", out)
	}
}

func TestWebFetchBinaryStillRejectedWithCharset(t *testing.T) {
	// Declaring a charset must not launder binary magic.
	srv := webFetchTestServer(t, "text/html; charset=windows-1252", []byte("%PDF-1.7\x00\x01"))
	f := &webFetchTool{}
	_, err := f.Execute(context.Background(), mustJSON(t, map[string]any{"url": srv.URL}))
	if err == nil || !strings.Contains(err.Error(), "PDF") {
		t.Errorf("PDF with charset: err = %v, want PDF binary rejection", err)
	}
}
