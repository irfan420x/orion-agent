package tools

// Fix2: one strict decode/validate shared by gate and tool, and
// deterministic interception teardown (verdicts land before the
// intercept is removed; close is idempotent and ordered).

import (
	"context"
	"encoding/json"
	"net"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestBrowserToolRejectsParserMismatchArgs(t *testing.T) {
	f := newFakeBiDi(t)
	tool := sessionTool(f.port(t))
	for _, args := range []string{
		`{"action":"extract","Action":"click","selector":"#x"}`,
		`{"ACTION":"click","selector":"#x"}`,
		`{"action":"extract","action":"click","selector":"#x"}`,
		`{"action":123,"Action":"click","selector":"#x"}`,
		`{"action":"navigate","url":"https://example.com/","Url":"https://evil.example/"}`,
		`{"action":"click","selector":"#safe","Selector":"#evil"}`,
		`{"action":"click","selector":"#x","bogus":1}`,
		`{"action":"click","selector":"#x","value":"v"}`,
		`{"action":"snapshot","url":"https://example.com/"}`,
		`{"action":"type","selector":"#q","value":null}`,
		`{"action":"snapshot","wait_ms":1.5}`,
		`{"action":"snapshot"} trailing`,
		`{"action":"navigate","url":"https://exam ple.com/"}`,
		`{"url":"https://example.com/"}`, // engine on extract: hidden field
		`{"action":"click","selector":""}`,
		`{"action":"click","selector":"#x","text":""}`,
	} {
		_, err := tool.Execute(context.Background(), json.RawMessage(args))
		if err == nil {
			t.Errorf("args %s: want invalid_args refusal", args)
			continue
		}
		if !strings.Contains(err.Error(), "invalid") && !strings.Contains(err.Error(), "browser") {
			t.Errorf("args %s: err %v", args, err)
		}
		if f.connCount() != 0 {
			t.Errorf("args %s dialed before refusal", args)
		}
	}
	if f.connCount() != 0 {
		t.Fatalf("dialed %d times for mismatched args; validation must precede any dial", f.connCount())
	}
}

// Teardown ordering: a verdict still resolving when the action
// ends must be delivered (failRequest) BEFORE removeIntercept /
// removal releases blocked requests, and events arriving
// during teardown must fail fast, never be released unseen.
func TestBrowserTeardownVerdictBeforeInterceptRemoval(t *testing.T) {
	release := make(chan struct{})
	entered := make(chan struct{}, 1)
	f := newFakeBiDi(t)
	swapResolver(t, &blockingResolver{release: release, entered: entered})
	// Hostname request: verdict blocks in DNS until released.
	f.pausedURLs = []string{"https://slow.example/ok"}
	tool := sessionTool(f.port(t))
	done := make(chan error, 1)
	go func() {
		_, err := tool.Execute(context.Background(), json.RawMessage(
			`{"action":"navigate","url":"https://example.com/","wait_ms":0}`))
		done <- err
	}()
	// Wait until the verdict is in-flight, then let teardown
	// start; removeIntercept must not appear while blocked.
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("verdict never entered resolver")
	}
	// Navigate itself also resolves example.com via the same
	// resolver; release after a beat and check ordering in the
	// recorded call sequence.
	time.Sleep(300 * time.Millisecond)
	if strings.Contains(f.joined(), "network.removeIntercept") &&
		!strings.Contains(f.joined(), "network.continueRequest") &&
		!strings.Contains(f.joined(), "network.failRequest") {
		t.Fatalf("intercept removed before verdict delivered: %q", f.joined())
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatalf("navigate: %v", err)
	}
	calls := strings.Split(f.joined(), ",")
	verdict, removal := -1, -1
	for i, c := range calls {
		if c == "network.continueRequest" || c == "network.failRequest" {
			verdict = i
		}
		if c == "network.removeIntercept" && removal < 0 {
			removal = i
		}
	}
	if verdict < 0 || removal < 0 || verdict > removal {
		t.Fatalf("call order %q: verdict must precede removeIntercept", f.joined())
	}
	// Exactly one teardown of each kind.
	if n := strings.Count(f.joined(), "network.removeIntercept"); n != 1 {
		t.Errorf("removeIntercept x%d, want 1", n)
	}
	if n := strings.Count(f.joined(), "session.unsubscribe"); n != 1 {
		t.Errorf("unsubscribe x%d, want 1", n)
	}
}

type blockingResolver struct {
	release chan struct{}
	entered chan struct{}
	once    sync.Once
}

func (b *blockingResolver) LookupIP(ctx context.Context, network, host string) ([]net.IP, error) {
	if host == "slow.example" {
		b.once.Do(func() { b.entered <- struct{}{} })
		select {
		case <-b.release:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return []net.IP{net.ParseIP("93.184.216.34")}, nil
}

// Lifecycle unit: events dispatched after quiesce begins are
// still tracked (their handlers fail the blocked request fast)
// and quiesce only reports idle when every handler finished;
// a timed-out quiesce reports false so teardown can refuse to
// remove the intercept (which would release blocked requests).
func TestCDPClientQuiesceDeterministic(t *testing.T) {
	release := make(chan struct{})
	var mu sync.Mutex
	var seen []bool // closing flag observed per handler
	c := &cdpClient{pending: map[int]chan cdpReply{}, done: make(chan struct{})}
	started := make(chan struct{}, 2)
	c.onEvent = func(method string, params json.RawMessage, sessionID string) {
		mu.Lock()
		seen = append(seen, c.isClosing())
		mu.Unlock()
		started <- struct{}{}
		<-release
	}
	c.dispatchEvent("Fetch.requestPaused", nil)
	<-started // handler running, closing still false
	// Quiesce with a handler stuck: must time out false, and
	// must mark closing so later handlers fail fast.
	if c.quiesceEvents(100 * time.Millisecond) {
		t.Fatal("quiesce reported idle with a handler in flight")
	}
	if !c.isClosing() {
		t.Fatal("quiesce did not mark client closing")
	}
	c.dispatchEvent("Fetch.requestPaused", nil) // during teardown: tracked, not dropped
	close(release)
	if !c.quiesceEvents(2 * time.Second) {
		t.Fatal("quiesce never reached idle after handlers finished")
	}
	mu.Lock()
	defer mu.Unlock()
	if len(seen) != 2 || seen[0] || !seen[1] {
		t.Fatalf("handler closing flags = %v, want [false true]", seen)
	}
	// Idempotent: second quiesce is immediately idle.
	if !c.quiesceEvents(time.Second) {
		t.Fatal("second quiesce not idle")
	}
}

// P1 new-context escapes: <base target>, formtarget and <area>
// must be refused like target=_blank; javascript:/ping anchors
// escape interception scope too.
func TestBrowserClickNewContextEscapesRefused(t *testing.T) {
	click := browserClickScript("#x", "", "https://example.com")
	for _, want := range []string{
		"base[target]", "formtarget", "area[href]", "ping",
		"javascript:", "_self", "_top", "_parent",
	} {
		if !strings.Contains(click, want) {
			t.Errorf("click script missing %q guard", want)
		}
	}
}

// P1 snapshot secrets: no 200-field cap that leaks field 201,
// contenteditable variants (plaintext-only, inherited,
// designMode) covered, overflow withholds text fail-closed.
func TestBrowserSnapshotSecretRedactionWholeClass(t *testing.T) {
	snap := browserSnapshotScript
	if strings.Contains(snap, "secrets.length >= 200") {
		t.Error("snapshot still caps secret collection at 200 fields (field 201 leaks)")
	}
	for _, want := range []string{"contenteditable", "isContentEditable", "designMode", "withheld"} {
		if !strings.Contains(snap, want) {
			t.Errorf("snapshot script missing %q", want)
		}
	}
}

// P1 passwordGuard: no fixed ancestor depth a login widget can
// nest past inside the target form; credential presence is
// decided for the target field/form (r384, Atlas fail2),
// bounded and fail-closed.
func TestBrowserPasswordGuardNoDepthBypass(t *testing.T) {
	click := browserClickScript("#x", "", "https://example.com")
	if strings.Contains(click, "depth < 6") {
		t.Error("passwordGuard still stops at ancestor depth 6")
	}
	for _, want := range []string{"deepHasPassword(form", "credential"} {
		if !strings.Contains(click, want) {
			t.Errorf("click script missing %q", want)
		}
	}
}

// P2 DOM bounds: no unbounded querySelectorAll('*') / spread of
// huge node lists in fixed scripts; walks are capped.
func TestBrowserScriptsDOMBounded(t *testing.T) {
	for name, script := range map[string]string{
		"snapshot": browserSnapshotScript,
		"click":    browserClickScript("#x", "", "https://example.com"),
	} {
		if strings.Contains(script, `querySelectorAll("*")`) {
			t.Errorf("%s script has unbounded querySelectorAll(\"*\")", name)
		}
		if strings.Contains(script, "[...parent.children]") {
			t.Errorf("%s script spreads unbounded sibling list", name)
		}
		if !strings.Contains(script, "TreeWalker") && !strings.Contains(script, "createTreeWalker") {
			t.Errorf("%s script lacks bounded TreeWalker scan", name)
		}
	}
}

// P2 event goroutines: dispatch is capped; overflow intercept
// events are failed fire-and-forget, never spawned unbounded
// and never dropped (a dropped paused request is released at
// teardown).
func TestCDPClientEventGoroutinesBounded(t *testing.T) {
	release := make(chan struct{})
	started := make(chan struct{}, 1000)
	c := &cdpClient{pending: map[int]chan cdpReply{}, done: make(chan struct{})}
	c.onEvent = func(method string, params json.RawMessage, sessionID string) {
		started <- struct{}{}
		<-release
	}
	overflow := 0
	c.onOverflow = func(method string, params json.RawMessage) (string, any, bool) {
		overflow++
		return "Fetch.failRequest", map[string]any{"requestId": "x"}, true
	}
	// No ws: sendOnly must fail soft, not panic.
	for i := 0; i < maxInflightEvents+50; i++ {
		c.dispatchEvent("Fetch.requestPaused", nil)
	}
	if overflow != 50 {
		t.Fatalf("overflow = %d, want 50 (cap %d)", overflow, maxInflightEvents)
	}
	close(release)
	// Fix3: overflow verdicts could not be written (no ws), so
	// the client is poisoned and quiesce must report false even
	// though handlers drained — teardown must not release the
	// blocked requests whose fail verdicts never landed.
	if c.quiesceEvents(2 * time.Second) {
		t.Fatal("quiesce reported clean after undeliverable overflow verdicts")
	}
	if !c.isPoisoned() {
		t.Fatal("overflow verdict failure did not poison client")
	}
	if n := len(started); n != maxInflightEvents {
		t.Fatalf("handlers started = %d, want cap %d", n, maxInflightEvents)
	}
}

// P2 handshake allocation: a peer streaming a huge header line
// without newline must be cut at the cap, not buffered whole.
func TestDialHandshakeLineBounded(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		buf := make([]byte, 4096)
		conn.Read(buf) // request
		conn.Write([]byte("HTTP/1.1 101 Switching Protocols\r\nX-Pad: "))
		conn.Write([]byte(strings.Repeat("A", 1<<20))) // no newline
		time.Sleep(2 * time.Second)
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	start := time.Now()
	_, err = dialCDPWebSocket(ctx, "ws://"+ln.Addr().String()+"/devtools/page/1")
	if err == nil || !strings.Contains(err.Error(), "cap") {
		t.Fatalf("err = %v, want handshake cap refusal", err)
	}
	if time.Since(start) > 3*time.Second {
		t.Fatalf("handshake cap took %v; line was buffered, not bounded", time.Since(start))
	}
}
