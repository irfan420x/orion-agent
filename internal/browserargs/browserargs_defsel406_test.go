package browserargs

// r406 lane A: Atlas 1ea7aa92 live retest — model attempted the
// navigate chain with value+text but no selector, parser refused
// invalid_args, type/click/title not done (20641 tokens). Value
// without selector on navigate now means the default-selector
// type leg (textarea[name=q] else input[name=q], resolved
// exactly-one-visible in-page at execution).

import "testing"

func TestParseNavigateChainDefsel406Accepted(t *testing.T) {
	for _, raw := range []string{
		`{"action":"navigate","url":"https://duckduckgo.com/","value":"orion search","text":"Search"}`,
		`{"action":"navigate","url":"https://duckduckgo.com/","value":"orion search"}`,
	} {
		a, err := Parse([]byte(raw))
		if err != nil {
			t.Fatalf("Parse(%s) refused: %v", raw, err)
		}
		if !a.DefaultSelector406 || a.Selector != "" || a.Value != "orion search" {
			t.Errorf("default-selector flag/fields wrong: %+v", a)
		}
		if !a.NavigateChain379b() || !a.ChainType379b() {
			t.Errorf("value-only chain not detected as type chain: %+v", a)
		}
	}
	// Explicit selector: flag stays off, chain unchanged.
	a, err := Parse([]byte(`{"action":"navigate","url":"https://example.com/","selector":"#q","value":"x","text":"Go"}`))
	if err != nil || a.DefaultSelector406 || !a.ChainType379b() {
		t.Errorf("explicit-selector chain changed: %+v err=%v", a, err)
	}
	// Value+text: click leg is the text, type leg is default.
	a, err = Parse([]byte(`{"action":"navigate","url":"https://example.com/","value":"x","text":"Go"}`))
	if err != nil {
		t.Fatalf("value+text refused: %v", err)
	}
	if sel, text, ok := a.ChainClick379b(); !ok || sel != "" || text != "Go" {
		t.Errorf("click leg = %q/%q/%v, want text Go", sel, text, ok)
	}
}

func TestParseNavigateChainDefsel406Refused(t *testing.T) {
	for _, raw := range []string{
		// Empty value still refused (clearing is standalone type).
		`{"action":"navigate","url":"https://example.com/","value":""}`,
		`{"action":"navigate","url":"https://example.com/","value":"","text":"Go"}`,
		// about:blank: no origin to bind the default type leg to.
		`{"action":"navigate","url":"about:blank","value":"x"}`,
		// Explicit empty selector still refused, not defaulted.
		`{"action":"navigate","url":"https://example.com/","selector":"","value":"x"}`,
		// r432: standalone defsel type accepted (see
		// browserargs_clickrepair432_test.go); clearing via
		// default selector still refused.
		`{"action":"type","value":"","expect_origin":"https://example.com"}`,
	} {
		if _, err := Parse([]byte(raw)); err == nil {
			t.Errorf("Parse(%s) accepted, want refusal", raw)
		}
	}
}
