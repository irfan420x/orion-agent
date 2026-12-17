package tools

import (
	"encoding/json"
	"strings"
	"testing"
)

// r342: both evaluate legs run scripts that always return a JSON
// string (or location.href). A non-string result used to return
// "" with nil error, masquerading downstream as a page-decode
// failure (CDP extract) or a tab-moved origin mismatch (BiDi
// currentURL). The decoders must fail closed naming the type.

func TestBrowserEvalType342CDP(t *testing.T) {
	ok := []string{
		`{"result":{"type":"string","value":"{\"a\":1}"}}`,
		`{"result":{"type":"string","value":""}}`,
	}
	for _, raw := range ok {
		v, err := decodeCDPEvaluate342(json.RawMessage(raw))
		if err != nil {
			t.Errorf("decode %s: %v", raw, err)
		}
		_ = v
	}
	if v, _ := decodeCDPEvaluate342(json.RawMessage(ok[0])); v != `{"a":1}` {
		t.Errorf("value = %q", v)
	}
	bad := []struct{ raw, want string }{
		{`{"result":{"type":"undefined"}}`, "undefined"},
		{`{"result":{"type":"object","subtype":"null","value":null}}`, "object"},
		{`{}`, "no string result"},
		{`{"result":{"type":"string","value":42}}`, "decode CDP evaluate reply"},
		{`not json`, "decode CDP evaluate reply"},
	}
	for _, tc := range bad {
		v, err := decodeCDPEvaluate342(json.RawMessage(tc.raw))
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("decode %s = %q, %v; want error containing %q", tc.raw, v, err, tc.want)
		}
	}
	// Exception leg: text preserved, empty text gets a default
	// instead of a trailing-colon blank.
	if _, err := decodeCDPEvaluate342(json.RawMessage(
		`{"result":{"type":"object"},"exceptionDetails":{"text":"boom"}}`)); err == nil ||
		!strings.Contains(err.Error(), "page script exception: boom") {
		t.Errorf("exception err = %v", err)
	}
	if _, err := decodeCDPEvaluate342(json.RawMessage(
		`{"result":{"type":"object"},"exceptionDetails":{}}`)); err == nil ||
		strings.HasSuffix(strings.TrimSpace(err.Error()), ":") {
		t.Errorf("empty exception err = %v", err)
	}
	// Browser-supplied type is sanitized/capped before the model.
	evil := `{"result":{"type":"x\nfake line ` + strings.Repeat("y", 200) + `"}}`
	if _, err := decodeCDPEvaluate342(json.RawMessage(evil)); err == nil ||
		strings.Contains(err.Error(), "\n") || len(err.Error()) > 200 {
		t.Errorf("evil type err = %q", err)
	}
}

func TestBrowserEvalType342BiDi(t *testing.T) {
	if v, err := decodeBiDiEvaluate342(json.RawMessage(
		`{"type":"success","result":{"type":"string","value":"https://example.com/"}}`)); err != nil ||
		v != "https://example.com/" {
		t.Errorf("success = %q, %v", v, err)
	}
	bad := []struct{ raw, want string }{
		{`{"type":"success","result":{"type":"undefined"}}`, "undefined"},
		{`{"type":"success","result":{"type":"object"}}`, "object"},
		{`{"result":{"type":"string","value":"x"}}`, "no string result"},
		{`{"type":"error","result":{"type":"string","value":"x"}}`, "error"},
		{`{"type":"exception","exceptionDetails":{"text":"kaboom"}}`, "kaboom"},
		{`{"type":"exception"}`, "page script exception"},
		{`not json`, "decode BiDi evaluate reply"},
	}
	for _, tc := range bad {
		v, err := decodeBiDiEvaluate342(json.RawMessage(tc.raw))
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("decode %s = %q, %v; want error containing %q", tc.raw, v, err, tc.want)
		}
	}
}
