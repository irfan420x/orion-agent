package tools

// Fix3 FINAL: close remaining fail-open classes by refusing
// ambiguous states — malformed intercept events poison teardown,
// a protocol barrier drains undispatched events before intercept
// removal, guard/secret scans refuse what they cannot prove
// (depth, cross-origin iframe, closed shadow), actions
// re-validate after focus/scroll handlers run, scripts run in an
// isolated realm the page cannot monkey-patch, extract
// redacts like snapshot. (Screenshot/type/CDP-session surface
// deleted in the unfreeze round.)

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestCDPClientPoisonFailsClosed(t *testing.T) {
	c := &cdpClient{pending: map[int]chan cdpReply{}, done: make(chan struct{})}
	c.onEvent = func(string, json.RawMessage, string) {}
	// Malformed paused event: no requestId to fail — teardown
	// must learn the client is poisoned, not drop it silently.
	g := newBrowserGuard(nil)
	g.handlePaused(context.Background(), c, json.RawMessage(`{"request":{"url":"https://127.0.0.1/"}}`), "")
	if c.quiesceEvents(time.Second) {
		t.Fatal("quiesce reported clean after malformed intercept event")
	}
	// Overflow verdict that cannot be written (no ws) poisons too.
	c2 := &cdpClient{pending: map[int]chan cdpReply{}, done: make(chan struct{})}
	release := make(chan struct{})
	c2.onEvent = func(string, json.RawMessage, string) { <-release }
	c2.onOverflow = overflowVerdict
	for i := 0; i < maxInflightEvents; i++ {
		c2.dispatchEvent("Fetch.requestPaused", json.RawMessage(`{"requestId":"r","request":{"url":"https://example.com/"}}`))
	}
	c2.dispatchEvent("Fetch.requestPaused", json.RawMessage(`{"requestId":"r2","request":{"url":"https://127.0.0.1/"}}`))
	close(release)
	if c2.quiesceEvents(2 * time.Second) {
		t.Fatal("quiesce reported clean after undeliverable overflow verdict")
	}
}

func TestBrowserTeardownBarrierBeforeRemoval(t *testing.T) {
	f := newFakeBiDi(t)
	tool := sessionTool(f.port(t))
	if _, err := tool.Execute(context.Background(), json.RawMessage(
		`{"action":"navigate","url":"https://example.com/","wait_ms":0}`)); err != nil {
		t.Fatal(err)
	}
	calls := strings.Split(f.joined(), ",")
	barrier, removal := -1, -1
	for i, c := range calls {
		if c == "session.status" {
			barrier = i
		}
		if c == "network.removeIntercept" && removal < 0 {
			removal = i
		}
	}
	if barrier < 0 || removal < 0 || barrier > removal {
		t.Fatalf("calls %q: session.status barrier must precede removeIntercept", f.joined())
	}
	// BiDi intercept is not scoped to one tab: a click opening a
	// new tab must still be intercepted.
	if strings.Contains(f.allParams(), `"contexts"`) {
		t.Fatalf("BiDi intercept scoped to contexts (new-tab escape): %q", f.allParams())
	}
}

func TestBrowserScriptsIsolatedRealm(t *testing.T) {
	// Headless extract CDP isolated world is covered by the
	// fake-CDP extract tests; session BiDi evaluate must carry
	// the sandbox realm.
	f2 := newFakeBiDi(t)
	tool2 := sessionTool(f2.port(t))
	if _, err := tool2.Execute(context.Background(), json.RawMessage(
		`{"action":"snapshot","wait_ms":0}`)); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(f2.allParams(), `"sandbox"`) {
		t.Fatalf("BiDi evaluate params lack sandbox realm: %q", f2.allParams())
	}
}
func TestBrowserGuardSecretEscapeFix3Scripts(t *testing.T) {
	click := browserClickScript("#x", "", "https://example.com")
	snap := browserSnapshotScript
	for name, script := range map[string]string{"click": click} {
		for _, want := range []string{
			"budget.overflow = true", // depth/iframe/shadow ambiguity fails closed
			"contentDocument",
			"includes(\"-\")", // closed-shadow suspect custom element
			"labeledControl",  // label activation forwarding
		} {
			if !strings.Contains(script, want) {
				t.Errorf("%s script missing %q", name, want)
			}
		}
		if strings.Contains(script, "depth > 8) return false") {
			t.Errorf("%s script depth cap still silently false", name)
		}
	}
	// Re-validation after page handlers run (scroll).
	if strings.Count(click, "validate()") < 2 || strings.Count(click, "checkEscape(") < 2 {
		t.Error("click script does not re-validate guard+escape after scrollIntoView")
	}
	// Snapshot secret collection pierces open shadow/iframe,
	// short secrets withhold, overflow hides selectors too —
	// except r381's whitelisted non-sensitive search/text field,
	// which keeps only a structural value-free selector
	// (safeSel381: no id segments, sensitive hints excluded by
	// safeSearch381, gated on overflow; behaviour pinned by
	// TestBrowserSnapRedact381*). Every other element's
	// selector stays blank on overflow.
	for _, want := range []string{"shadowRoot", "contentDocument", "overflow = true",
		"const safe = overflow ? safeSearch381(el) : null;",
		"selector: safe ? safeSel381(el).slice(0, 512) : (overflow ? \"\" : redact(sel(el)).slice(0, 512))"} {
		if !strings.Contains(snap, want) {
			t.Errorf("snapshot script missing %q", want)
		}
	}
	if !strings.Contains(snap, "v.length < 4) { overflow = true;") {
		t.Error("snapshot does not withhold on secrets shorter than 4 chars")
	}
	// Extract redacts editable values like snapshot.
	if !strings.Contains(browserExtractScript, "withheld") ||
		!strings.Contains(browserExtractScript, "isContentEditable") {
		t.Error("extract script lacks editable-secret redaction")
	}
}

func TestExtractResultStripsSecrets(t *testing.T) {
	page := &browserPage{
		Title: "T", URL: "https://example.com/cb?token=SECRETQUERY#frag",
		Text: "hello",
	}
	page.Links = append(page.Links,
		struct {
			Text string `json:"text"`
			Href string `json:"href"`
		}{Text: "x", Href: "https://example.com/a?key=SECRETQUERY"},
		struct {
			Text string `json:"text"`
			Href string `json:"href"`
		}{Text: "y", Href: "javascript:alert(1)"},
	)
	out := shapeBrowserResult(page, 8000, false)
	if strings.Contains(out, "SECRETQUERY") || strings.Contains(out, "javascript:") {
		t.Fatalf("extract result leaks secrets:\n%s", out)
	}
}
