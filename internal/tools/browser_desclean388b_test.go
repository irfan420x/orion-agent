package tools

// r388 lane B: the browser definition is resent in the tools
// list on every provider step after reveal (costtrim387b
// removed the duplicate history copy; this definitions copy
// remains). Pin a byte budget plus every operative rule the
// compressed text must keep, and the unchanged schema shape.

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestBrowserDefinitionLean388b(t *testing.T) {
	tool, err := newBrowserTool(BrowserDeps{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	def := tool.Definition()
	raw, err := json.Marshal(def)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("browser definition JSON = %d chars", len(raw))
	if len(raw) > 2750 {
		t.Errorf("browser definition JSON = %d chars, want <= 2750 (resent every step)", len(raw))
	}
	if def.Name != "browser" {
		t.Errorf("name = %q, want browser", def.Name)
	}
	props, ok := def.Parameters["properties"].(map[string]any)
	if !ok {
		t.Fatalf("properties shape changed: %T", def.Parameters["properties"])
	}
	wantTypes := map[string]string{
		"action": "string", "url": "string", "selector": "string",
		"text": "string", "value": "string", "direction": "string",
		"expect_origin": "string", "steps": "array", "max_chars": "integer", "wait_ms": "integer",
	}
	if len(props) != len(wantTypes) {
		t.Errorf("properties = %d, want %d", len(props), len(wantTypes))
	}
	for name, want := range wantTypes {
		p, ok := props[name].(map[string]any)
		if !ok || p["type"] != want {
			t.Errorf("property %s = %v, want type %s", name, props[name], want)
		}
	}
	// Every operative rule the pre-trim text carried.
	for _, want := range []string{
		"extract", "no login state", "browser.session.enabled", "9222",
		"auto-launches", "real browser window", "Origin",
		"expect_origin", "approval", "never submits", "scroll",
		"cookies/storage never returned", "password/OTP/payment",
		"loopback/private", "always-allow never covers",
		"ONE-CALL ACT", "duckduckgo.com", "input[name=q]",
		"types only", "clicks only", "public https only",
		"max 512 bytes", "exactly one of selector/text",
	} {
		if !strings.Contains(string(raw), want) {
			t.Errorf("definition missing operative rule %q", want)
		}
	}
}
