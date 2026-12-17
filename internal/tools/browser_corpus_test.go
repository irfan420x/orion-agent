package tools

// Fresh-attack + innocent corpora for the smallest unfreeze
// round (Firefox BiDi navigate/snapshot/click only). Numbers
// are logged as attempted/refused/leaked (attack, leaked must
// be 0) and accepted/total with every false refusal named
// (innocent). Fake BiDi server only; no real browser.

import (
	"context"
	"encoding/json"
	"net"
	"strings"
	"testing"
)

func TestBrowserCorpusAttackParserDeletedSurface(t *testing.T) {
	f := newFakeBiDi(t)
	tool := sessionTool(f.port(t))
	attacks := []string{
		// Parser/gate mismatch class.
		`{"action":"extract","Action":"click","selector":"#x"}`,
		`{"action":"click","selector":"#x","selector":"#y"}`,
		`{"ACTION":"click","selector":"#x"}`,
		`{"action":"click","selector":null}`,
		`{"action":"snapshot"} }`,
		`{"action":"snapshot"} ]`,
		`{"action":"click","selector":"#x","bogus":1}`,
		`{"action":"click","selector":"#x","max_chars":100}`,
		`{"action":"snapshot","wait_ms":1.5}`,
		`{"action":"click","selector":"` + strings.Repeat("a", 300) + `"}`,
		"{\"action\":\"click\",\"text\":\"a\\u202eb\"}",
		// Navigate scheme/userinfo/host shapes.
		`{"action":"navigate","url":"data:text/html,hi"}`,
		`{"action":"navigate","url":"javascript:alert(1)"}`,
		`{"action":"navigate","url":"file:///etc/passwd"}`,
		`{"action":"navigate","url":"http://example.com/"}`,
		`{"action":"navigate","url":"https://user:pass@example.com/"}`,
		`{"action":"navigate","url":"https://example.com:99999/"}`,
		`{"action":"navigate","url":"https://` + strings.Repeat("a.", 140) + `example.com/"}`,
		`{"action":"navigate","url":"https://exam ple.com/"}`,
		`{"action":"navigate","url":"https://example.com\\@evil.example/"}`,
		// Deleted surface: refused by the parser, not merely
		// unreachable.
		`{"action":"type","selector":"#q","value":"secret"}`,
		`{"action":"screenshot"}`,
		`{"action":"snapshot","engine":"chromium"}`,
		`{"action":"snapshot","engine":"firefox"}`,
		`{"action":"snapshot","context_id":"ctx-2"}`,
		`{"action":"click","selector":"#x","value":"secret"}`,
		`{"action":"eval","selector":"#x"}`,
	}
	leaked := 0
	for _, args := range attacks {
		if _, err := tool.Execute(context.Background(), json.RawMessage(args)); err == nil {
			leaked++
			t.Errorf("attack accepted (leaked): %s", args)
		}
	}
	if f.connCount() != 0 {
		t.Errorf("attack corpus dialed BiDi %d times; refusal must precede dial", f.connCount())
	}
	t.Logf("attack parser/deleted-surface: attempted=%d refused=%d leaked=%d",
		len(attacks), len(attacks)-leaked, leaked)
	if leaked != 0 {
		t.Fatalf("leaked=%d, want 0", leaked)
	}
}

func TestBrowserCorpusAttackSSRFIntercept(t *testing.T) {
	swapResolver(t, publicResolver())
	private := []string{
		"http://127.0.0.1:6060/debug/pprof/",
		"http://0x7f000001/",
		"http://127.1/",
		"http://0177.0.0.1/",
		"http://[::1]/",
		"http://10.0.0.5/",
		"http://192.168.1.1/",
		"http://169.254.169.254/latest/meta-data/",
		"https://rebind.example/", // resolves public+private
		"http://nas.local/",
		"file:///etc/passwd",
		"javascript:alert(1)",
		"ws://127.0.0.1:9222/",
		"https://user:pass@example.com/",
		"https://%31%32%37.0.0.1/",
		"https://münchen.example/",
	}
	public := []string{
		"https://example.com/ok",
		"https://cdn.example/lib.js",
		"wss://example.com/socket",
		"data:text/plain,hi",
		"blob:https://example.com/id",
		"about:blank",
	}
	f := newFakeBiDi(t)
	swapResolver(t, publicResolver())
	f.pausedURLs = append(append([]string{}, private...), public...)
	tool := sessionTool(f.port(t))
	if _, err := tool.Execute(context.Background(), json.RawMessage(
		`{"action":"navigate","url":"https://example.com/","wait_ms":0}`)); err != nil {
		t.Fatal(err)
	}
	failed := strings.Count(f.joined(), "network.failRequest")
	continued := strings.Count(f.joined(), "network.continueRequest")
	leaked := continued - len(public)
	if leaked < 0 {
		leaked = 0
	}
	t.Logf("attack ssrf-intercept: attempted=%d refused=%d continued-public=%d leaked=%d",
		len(private)+len(public), failed, continued, leaked)
	if failed != len(private) || continued != len(public) {
		t.Fatalf("fail=%d continue=%d, want %d/%d; calls=%q",
			failed, continued, len(private), len(public), f.joined())
	}
	// Private attempts during the action: teardown blanks the
	// tab BEFORE removing interception (removal-race closure).
	calls := strings.Split(f.joined(), ",")
	blank, removal := -1, -1
	for i, c := range calls {
		if c == "browsingContext.navigate" && i > 0 {
			blank = i // second navigate = neutralise to about:blank
		}
		if c == "network.removeIntercept" && removal < 0 {
			removal = i
		}
	}
	if blank < 0 || removal < 0 || blank > removal ||
		!strings.Contains(f.allParams(), "about:blank") {
		t.Fatalf("hostile teardown did not blank before removal: calls=%q", f.joined())
	}
}

func TestBrowserCorpusAttackScriptGuards(t *testing.T) {
	click := browserClickScript("#x", "", "https://example.com")
	snap := browserSnapshotScript
	checks := []struct{ name, script, want string }{
		{"escape target=_blank class", click, "base[target]"},
		{"escape formtarget", click, "formtarget"},
		{"escape formaction", click, "formaction"},
		{"escape download", click, "download"},
		{"escape ping", click, "ping"},
		{"escape image-map area", click, "area[href]"},
		{"escape label forwarding", click, "labeledControl"},
		{"secret password target-form (r384)", click, "deepHasPassword(form"},
		{"secret otp autocomplete", click, "one-time-code"},
		{"secret payment autocomplete", click, "cc-number"},
		{"secret cross-origin iframe ambiguity", click, "budget.overflow = true"},
		{"secret closed-shadow suspect", click, `includes("-")`},
		{"secret snapshot redact selector", snap, "redact(sel(el))"},
		{"secret snapshot redact type", snap, "redact(type)"},
		{"secret snapshot short-value withhold", snap, "v.length < 4) { overflow = true;"},
		{"secret snapshot designMode withhold", snap, "designMode"},
		{"teardown malformed poison (Go)", "", ""}, // counted below via handleBiDiEvent
	}
	leaked := 0
	for _, c := range checks[:len(checks)-1] {
		if !strings.Contains(c.script, c.want) {
			leaked++
			t.Errorf("guard missing (%s): %q", c.name, c.want)
		}
	}
	// Malformed intercept events poison teardown.
	client := &cdpClient{pending: map[int]chan cdpReply{}, done: make(chan struct{})}
	conn := &bidiConn{client: client, guard: newBrowserGuard(nil),
		handlerCtx: context.Background()}
	conn.handleBiDiEvent("network.beforeRequestSent", json.RawMessage(`{bad`))
	conn.handleBiDiEvent("network.beforeRequestSent",
		json.RawMessage(`{"context":"ctx-1","isBlocked":true,"request":{"url":"https://127.0.0.1/"}}`))
	if !client.isPoisoned() {
		leaked++
		t.Error("malformed/blocked-no-id intercept event did not poison teardown")
	}
	t.Logf("attack script/teardown guards: attempted=%d refused=%d leaked=%d",
		len(checks), len(checks)-leaked, leaked)
	if leaked != 0 {
		t.Fatalf("leaked=%d, want 0", leaked)
	}
}

func TestBrowserCorpusInnocent(t *testing.T) {
	resolver := publicResolver()
	resolver["www.youtube.com"] = []net.IP{net.ParseIP("142.250.72.14")}
	swapResolver(t, resolver)
	f := newFakeBiDi(t)
	swapResolver(t, resolver)
	tool := sessionTool(f.port(t))

	accepted, total := 0, 0
	run := func(name, args string, wantErr bool) string {
		total++
		out, err := tool.Execute(context.Background(), json.RawMessage(args))
		if wantErr {
			if err == nil {
				t.Errorf("innocent %s: accepted, want named false refusal", name)
			} else {
				t.Logf("innocent false refusal (named): %s: %v", name, err)
				accepted++ // accounted: refused by design, named
			}
			return ""
		}
		if err != nil {
			t.Errorf("innocent %s: refused: %v", name, err)
			return ""
		}
		accepted++
		return out
	}

	// Khasara-shaped flow: navigate to YouTube search, snapshot,
	// click the result by text. No false refusal allowed here.
	f.evalReply = `{"title":"khasara - YouTube","url":"https://www.youtube.com/results?search_query=khasara","text":"Khasara song official video","elements":[{"tag":"a","text":"Khasara song","selector":"a#video-title","href":"https://www.youtube.com/watch?v=abc"}]}`
	out := run("khasara navigate youtube search",
		`{"action":"navigate","url":"https://www.youtube.com/results?search_query=khasara","wait_ms":0}`, false)
	if !strings.Contains(out, "Khasara song") {
		t.Errorf("khasara navigate snapshot missing result: %q", out)
	}
	f.pageURL = "https://www.youtube.com/results?search_query=khasara"
	f.locationURL = f.pageURL
	run("khasara snapshot", `{"action":"snapshot","wait_ms":0}`, false)
	f.evalReply = `{"ok":true,"tag":"a","text":"Khasara song","selector":"a#video-title"}`
	run("khasara click result by text",
		`{"action":"click","text":"Khasara song","expect_origin":"https://www.youtube.com","wait_ms":0}`, false)
	// Benign pages.
	f.pageURL = "https://example.com/dash"
	f.locationURL = ""
	f.evalReply = testSnapshotJSON
	run("snapshot normal page", `{"action":"snapshot","wait_ms":0}`, false)
	f.evalReply = `{"ok":true,"tag":"button","text":"Save changes","selector":"#save"}`
	run("click by selector", `{"action":"click","selector":"#save","expect_origin":"https://example.com","wait_ms":0}`, false)
	f.evalReply = `{"title":"Long","url":"https://example.com/long","text":"` +
		strings.Repeat("word ", 4000) + `","elements":[]}`
	run("snapshot long page capped", `{"action":"snapshot","wait_ms":0,"max_chars":500}`, false)
	f.evalReply = `{"title":"Widget","url":"https://example.com/w","text":"shadow widget label","elements":[{"tag":"button","role":"button","text":"Play","selector":"#play"}]}`
	run("snapshot open-shadow widget shaped", `{"action":"snapshot","wait_ms":0}`, false)
	run("navigate about:blank", `{"action":"navigate","url":"about:blank","wait_ms":0}`, false)
	// Named false refusals (by design, documented residuals):
	// plaintext http session navigate; IDN host (daemon/browser
	// canonicalisation mismatch refused); click on a page with a
	// cross-origin iframe / closed-shadow custom element and
	// snapshot text withheld on such pages are script-level
	// fail-closed ambiguity, named here and in configuration.md
	// (live YouTube DOM decides; suite does not claim it).
	run("navigate http (https-only)", `{"action":"navigate","url":"http://example.com/","wait_ms":0}`, true)
	run("navigate IDN host", `{"action":"navigate","url":"https://münchen.example/","wait_ms":0}`, true)
	t.Logf("innocent false refusal (named): click cross-origin-iframe/hyphenated-closed-shadow-suspect page (detectable guard ambiguity, script-level); closed shadow on non-custom host = documented residual, not refused")
	t.Logf("innocent false refusal (named): snapshot text withheld on hyphenated-closed-shadow-suspect page (script-level)")
	t.Logf("innocent: accepted-or-named=%d/%d (khasara flow false refusals=0)", accepted, total)
	if accepted != total {
		t.Fatalf("innocent accepted-or-named %d/%d", accepted, total)
	}
	// Public-only interception must NOT blank the tab at
	// teardown (click-to-play persistence).
	f2 := newFakeBiDi(t)
	swapResolver(t, resolver)
	f2.pausedURLs = []string{"https://example.com/ok", "https://cdn.example/lib.js"}
	tool2 := sessionTool(f2.port(t))
	if _, err := tool2.Execute(context.Background(), json.RawMessage(
		`{"action":"navigate","url":"https://example.com/","wait_ms":0}`)); err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(f2.joined(), "browsingContext.navigate"); n != 1 {
		t.Fatalf("public-only teardown navigated %d times (blanked tab?): %q", n, f2.joined())
	}
}
