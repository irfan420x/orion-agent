package browserargs

// r432: standalone type value-without-selector takes the defsel406
// path (exactly-one-visible textarea/input[name=q] at execution);
// clearing a field still needs an explicit selector.

import "testing"

func TestParseStandaloneTypeDefsel432(t *testing.T) {
	a, err := Parse([]byte(`{"action":"type","value":"orion agent","expect_origin":"https://duckduckgo.com"}`))
	if err != nil {
		t.Fatalf("standalone defsel type refused: %v", err)
	}
	if !a.DefaultSelector406 || a.Selector != "" || a.Value != "orion agent" ||
		a.ExpectOrigin != "https://duckduckgo.com" {
		t.Errorf("standalone defsel fields wrong: %+v", a)
	}
	// Explicit selector unchanged, flag off.
	a, err = Parse([]byte(`{"action":"type","selector":"#q","value":"x","expect_origin":"https://example.com"}`))
	if err != nil || a.DefaultSelector406 {
		t.Errorf("explicit-selector type changed: %+v err=%v", a, err)
	}
	for _, raw := range []string{
		// Clearing via default selector is ambiguous: refused.
		`{"action":"type","value":"","expect_origin":"https://example.com"}`,
		// No value at all: refused.
		`{"action":"type","expect_origin":"https://example.com"}`,
		// Explicit empty selector: refused, not defaulted.
		`{"action":"type","selector":"","value":"x","expect_origin":"https://example.com"}`,
		// Origin binding still required.
		`{"action":"type","value":"x"}`,
	} {
		if _, err := Parse([]byte(raw)); err == nil {
			t.Errorf("Parse(%s) accepted, want refusal", raw)
		}
	}
}
