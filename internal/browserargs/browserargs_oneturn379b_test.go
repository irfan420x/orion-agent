package browserargs

// r379 lane B: composite navigate (navigate+type+click in one
// call, Atlas d1fb99ee). Parse must accept the chained fields on
// navigate only, with the same caps/control rules as click/type,
// and refuse ambiguous or unbindable combinations.

import "testing"

func TestParseNavigateChain379bAccepted(t *testing.T) {
	a, err := Parse([]byte(`{"action":"navigate","url":"https://duckduckgo.com/","selector":"input[name=q]","value":"orion search","text":"Search"}`))
	if err != nil {
		t.Fatalf("full chain refused: %v", err)
	}
	if a.Selector != "input[name=q]" || a.Value != "orion search" || a.Text != "Search" {
		t.Errorf("chain fields lost: %+v", a)
	}
	// type only, click-by-text only, click-by-selector only.
	for _, raw := range []string{
		`{"action":"navigate","url":"https://example.com/","selector":"#q","value":"x"}`,
		`{"action":"navigate","url":"https://example.com/","text":"Docs"}`,
		`{"action":"navigate","url":"https://example.com/","selector":"#go"}`,
		`{"action":"navigate","url":"https://example.com/"}`,
	} {
		if _, err := Parse([]byte(raw)); err != nil {
			t.Errorf("Parse(%s) refused: %v", raw, err)
		}
	}
}

func TestParseNavigateChain379bRefused(t *testing.T) {
	for _, raw := range []string{
		// value without selector: nothing to type into.
		`{"action":"navigate","url":"https://example.com/","value":"x"}`,
		// empty value: clearing after navigate is meaningless and
		// indistinguishable from absent downstream.
		`{"action":"navigate","url":"https://example.com/","selector":"#q","value":""}`,
		// selector+text without value: ambiguous click target.
		`{"action":"navigate","url":"https://example.com/","selector":"#go","text":"Go"}`,
		// about:blank has no origin to bind type/click approval to.
		`{"action":"navigate","url":"about:blank","selector":"#q","value":"x"}`,
		`{"action":"navigate","url":"about:blank","text":"Go"}`,
		// expect_origin is derived from url, never model-supplied here.
		`{"action":"navigate","url":"https://example.com/","selector":"#q","value":"x","expect_origin":"https://example.com"}`,
		// chain fields stay navigate-only: extract/auto refuse them.
		`{"action":"extract","url":"https://example.com/","selector":"#q","value":"x"}`,
		`{"action":"auto","url":"https://example.com/","text":"Go"}`,
	} {
		if _, err := Parse([]byte(raw)); err == nil {
			t.Errorf("Parse(%s) accepted, want refusal", raw)
		}
	}
}
