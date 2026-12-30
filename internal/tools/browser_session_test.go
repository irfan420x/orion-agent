package tools

// Browser existing-session control: Firefox WebDriver BiDi
// (loopback 9222), DOM-first navigate/snapshot/click. Fake BiDi
// server on loopback; no real browser, no visible window.

import (
	"bufio"
	"context"
	"crypto/sha1"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

const testSnapshotJSON = `{"title":"Dash","url":"https://example.com/dash?token=SECRETQUERY","text":"Welcome back","elements":[{"tag":"button","role":"button","text":"Save changes","selector":"#save"},{"tag":"input","type":"password","label":"Password","selector":"#pw"},{"tag":"a","text":"Docs","selector":"a.docs","href":"https://example.com/docs?key=SECRETQUERY"}]}`

type fakeSessionServer struct {
	refusePress bool
	allowKeys   *int
	srv         *httptest.Server
	mu          sync.Mutex
	// methods + raw params in arrival order
	calls         []string
	params        []string
	conns         int
	evalReply     string // JSON string returned by evaluate
	hangOn        string // method that never replies
	bidiErr       bool   // reply BiDi-style error to getTree
	pageURL       string // context/target URL (default example.com/dash)
	sessionNewErr bool   // session.new errors (session already exists)
	locationURL   string // in-page location.href (default: pageURL)
	pausedURLs    []string
	interceptOn   bool
	pausedSent    bool
	dialogMessage string // r326b: userPromptOpened sent on first evaluate
	dialogSent    bool
	subscribed326 map[string]bool // r326b: events from session.subscribe
	verdicts      int             // network.fail/continueRequest calls recorded
	contErr328    bool            // r328b: error reply to network.continueRequest
	treeURLs875   []string        // r875: getTree context URLs (ctx-1..n); nil = default pair
}

func (f *fakeSessionServer) port(t *testing.T) int {
	t.Helper()
	u, err := url.Parse(f.srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	p, _ := strconv.Atoi(u.Port())
	return p
}

func (f *fakeSessionServer) record(method string, params json.RawMessage) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, method)
	f.params = append(f.params, string(params))
	if method == "network.failRequest" || method == "network.continueRequest" {
		f.verdicts++
	}
}

func (f *fakeSessionServer) joined() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return strings.Join(f.calls, ",")
}

func (f *fakeSessionServer) allParams() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return strings.Join(f.params, "\n")
}

func (f *fakeSessionServer) connCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.conns
}

func (f *fakeSessionServer) serveWS(w http.ResponseWriter, r *http.Request) {
	key := r.Header.Get("Sec-WebSocket-Key")
	h := sha1.Sum([]byte(key + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"))
	hj, ok := w.(http.Hijacker)
	if !ok {
		http.Error(w, "no hijack", 500)
		return
	}
	conn, rw, err := hj.Hijack()
	if err != nil {
		return
	}
	defer conn.Close()
	f.mu.Lock()
	f.conns++
	f.mu.Unlock()
	fmt.Fprintf(rw, "HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: %s\r\n\r\n",
		base64.StdEncoding.EncodeToString(h[:]))
	rw.Flush()
	var writeMu sync.Mutex
	sendJSON := func(v any) {
		b, _ := json.Marshal(v)
		writeMu.Lock()
		defer writeMu.Unlock()
		writeServerFrame(conn, true, 0x1, b)
	}
	br := bufio.NewReader(conn)
	for {
		opcode, payload, err := readClientFrame(br)
		if err != nil || opcode == 0x8 {
			return
		}
		if opcode != 0x1 {
			continue
		}
		var msg struct {
			ID     int             `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		if json.Unmarshal(payload, &msg) != nil {
			continue
		}
		f.record(msg.Method, msg.Params)
		if msg.Method == "session.subscribe" || msg.Method == "session.unsubscribe" {
			// r326b: like real Firefox, events are only delivered
			// to subscribers — an unsubscribed dialog never fires.
			var sp struct {
				Events []string `json:"events"`
			}
			_ = json.Unmarshal(msg.Params, &sp)
			f.mu.Lock()
			if f.subscribed326 == nil {
				f.subscribed326 = map[string]bool{}
			}
			for _, ev := range sp.Events {
				f.subscribed326[ev] = msg.Method == "session.subscribe"
			}
			f.mu.Unlock()
		}
		if msg.Method == "network.addIntercept" {
			f.mu.Lock()
			f.interceptOn = true
			f.mu.Unlock()
		}
		if f.hangOn == msg.Method {
			continue // never reply: client timeout must bound it
		}
		// Simulate intercepted requests during navigate/click.
		f.mu.Lock()
		sendPaused := f.interceptOn && !f.pausedSent && len(f.pausedURLs) > 0 &&
			(msg.Method == "browsingContext.navigate" || msg.Method == "script.evaluate")
		if sendPaused {
			f.pausedSent = true
		}
		paused := append([]string(nil), f.pausedURLs...)
		verdictBase := f.verdicts
		// r326b: a JS dialog raised during evaluate blocks page
		// JS in a real browser until dismissed, so the evaluate
		// reply is held until handleUserPrompt is recorded
		// (same determinism shape as the paused-request hold).
		sendDialog := f.dialogMessage != "" && !f.dialogSent &&
			f.subscribed326["browsingContext.userPromptOpened"] &&
			msg.Method == "script.evaluate"
		if sendDialog {
			f.dialogSent = true
		}
		dialogMessage := f.dialogMessage
		f.mu.Unlock()
		if sendDialog {
			sendJSON(map[string]any{"type": "event", "method": "browsingContext.userPromptOpened",
				"params": map[string]any{"context": "ctx-1", "type": "confirm",
					"message": dialogMessage, "defaultValue": "SECRETDEFAULT"}})
		}
		if sendPaused {
			for i, u := range paused {
				sendJSON(map[string]any{"type": "event", "method": "network.beforeRequestSent",
					"params": map[string]any{"context": "ctx-1", "isBlocked": true,
						"request": map[string]any{"request": fmt.Sprintf("req-%d", i), "url": u}}})
			}
		}
		reply := func(result any) {
			send := func() {
				sendJSON(map[string]any{"id": msg.ID, "type": "success", "result": result})
			}
			if !sendPaused && !sendDialog {
				send()
				return
			}
			// SSRF teardown-race determinism (Nova ssrf-192,
			// shape A): hold the navigate/evaluate reply until
			// every paused request's verdict is recorded, so
			// the action cannot reach conn.close()/quiesce
			// (closing=true, late handlers fail-all) before
			// classification. The wait runs in its own
			// goroutine: this read loop must keep recording
			// the verdict frames it is waiting for. Bounded,
			// so a real verdict regression fails the exact
			// count assertions instead of hanging.
			go func() {
				deadline := time.Now().Add(10 * time.Second)
				for time.Now().Before(deadline) {
					f.mu.Lock()
					n := f.verdicts
					dismissed := false
					for _, c := range f.calls {
						if c == "browsingContext.handleUserPrompt" {
							dismissed = true
						}
					}
					f.mu.Unlock()
					if (!sendPaused || n >= verdictBase+len(paused)) &&
						(!sendDialog || dismissed) {
						break
					}
					time.Sleep(time.Millisecond)
				}
				send()
			}()
		}
		switch msg.Method {
		case "network.addIntercept":
			reply(map[string]any{"intercept": "int-1"})
		case "session.new":
			if f.sessionNewErr {
				sendJSON(map[string]any{"id": msg.ID, "type": "error", "error": "session not created", "message": "session already exists"})
				continue
			}
			reply(map[string]any{"sessionId": "s1", "capabilities": map[string]any{"browserName": "firefox"}})
		case "browsingContext.getTree":
			if f.bidiErr {
				sendJSON(map[string]any{"id": msg.ID, "type": "error", "error": "unknown error", "message": "no contexts"})
				continue
			}
			if f.treeURLs875 != nil {
				ctxs := make([]map[string]any, len(f.treeURLs875))
				for i, u := range f.treeURLs875 {
					ctxs[i] = map[string]any{
						"context": fmt.Sprintf("ctx-%d", i+1), "url": u, "children": []any{}}
				}
				reply(map[string]any{"contexts": ctxs})
				continue
			}
			page := f.pageURL
			if page == "" {
				page = "https://example.com/dash"
			}
			reply(map[string]any{"contexts": []map[string]any{
				{"context": "ctx-1", "url": page, "children": []any{}},
				{"context": "ctx-2", "url": "https://example.com/other", "children": []any{}},
			}})
		case "network.continueRequest":
			if f.contErr328 {
				sendJSON(map[string]any{"id": msg.ID, "type": "error", "error": "no such request", "message": "continue refused"})
				continue
			}
			reply(map[string]any{})
		case "browsingContext.navigate":
			reply(map[string]any{"navigation": "n1", "url": "https://example.com/"})
		case "script.evaluate":
			reply(map[string]any{"type": "success", "result": map[string]any{"type": "string", "value": f.evalValue(msg.Params)}})
		default:
			reply(map[string]any{})
		}
	}
}

func (f *fakeSessionServer) evalValue(params json.RawMessage) string {
	if strings.Contains(string(params), "orion-pre-press") {
		if f.refusePress {
			return "changed"
		}
		return "ready"
	}
	if strings.Contains(string(params), "orion-pre-key") {
		if f.allowKeys != nil {
			if *f.allowKeys <= 0 {
				return "changed"
			}
			*f.allowKeys--
		}
		return "ready"
	}
	if strings.Contains(string(params), "orion-location") {
		if f.locationURL != "" {
			return f.locationURL
		}
		if f.pageURL != "" {
			return f.pageURL
		}
		return "https://example.com/dash"
	}
	return f.evalReply
}

func newFakeBiDi(t *testing.T) *fakeSessionServer {
	t.Helper()
	swapResolver(t, publicResolver())
	f := &fakeSessionServer{evalReply: testSnapshotJSON}
	mux := http.NewServeMux()
	mux.HandleFunc("/session", func(w http.ResponseWriter, r *http.Request) { f.serveWS(w, r) })
	f.srv = httptest.NewServer(mux)
	t.Cleanup(f.srv.Close)
	return f
}

func sessionTool(bidiPort int) *browserTool {
	tool, err := newBrowserTool(BrowserDeps{
		Enabled: true, Binary: "sh",
		SessionEnabled: true, BiDiPort: bidiPort,
	}, nil)
	if err != nil {
		panic(err)
	}
	return tool
}

func TestBrowserSessionGatedOffSeparately(t *testing.T) {
	f := newFakeBiDi(t)
	// Headless enabled, session NOT opted in: refuse, zero dials.
	tool, err := newBrowserTool(BrowserDeps{Enabled: true, Binary: "sh", BiDiPort: f.port(t)}, nil)
	if err != nil {
		t.Fatal(err)
	}
	_, err = tool.Execute(context.Background(), json.RawMessage(`{"action":"snapshot"}`))
	if err == nil || !strings.Contains(err.Error(), "session") {
		t.Fatalf("err = %v, want session-not-enabled refusal", err)
	}
	if f.connCount() != 0 {
		t.Fatalf("dialed BiDi %d times while session gated off", f.connCount())
	}
}

func TestBrowserSessionBiDiSnapshotRedacts(t *testing.T) {
	f := newFakeBiDi(t)
	tool := sessionTool(f.port(t))
	out, err := tool.Execute(context.Background(), json.RawMessage(`{"action":"snapshot"}`))
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	for _, want := range []string{"Dash", "Welcome back", "#save", "Save changes", "password"} {
		if !strings.Contains(out, want) {
			t.Errorf("output missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "SECRETQUERY") {
		t.Fatalf("snapshot leaked URL query secret:\n%s", out)
	}
	for _, want := range []string{"session.new", "browsingContext.getTree", "script.evaluate"} {
		if !strings.Contains(f.joined(), want) {
			t.Errorf("BiDi calls %q missing %s", f.joined(), want)
		}
	}
	// The fixed snapshot script must never read field values or storage.
	script := f.allParams()
	for _, banned := range []string{"document.cookie", "localStorage", "sessionStorage"} {
		if strings.Contains(script, banned) {
			t.Errorf("snapshot script contains banned %q", banned)
		}
	}
	// Close nothing on the user's browser. session.end IS ours to
	// call when session.new succeeded (live Firefox keeps the session
	// after the socket closes and refuses later ones otherwise) —
	// see TestBrowserSessionEndsOwnSessionOnly.
	for _, banned := range []string{"browser.close", "browsingContext.close"} {
		if strings.Contains(f.joined(), banned) {
			t.Errorf("called %s on the user's browser", banned)
		}
	}
	if !strings.Contains(f.joined(), "session.end") {
		t.Errorf("own session was not ended (calls=%q): the next session.new would hit Firefox's active-session limit", f.joined())
	}
}

func TestBrowserSessionBiDiNavigateGuardBeforeDial(t *testing.T) {
	swapResolver(t, publicResolver())
	f := newFakeBiDi(t)
	tool := sessionTool(f.port(t))
	for _, raw := range []string{
		"http://127.0.0.1:6060/debug/pprof/",
		"https://user:pass@example.com/",
		"file:///etc/passwd",
		"javascript:alert(1)",
	} {
		args, _ := json.Marshal(map[string]string{"action": "navigate", "url": raw})
		if _, err := tool.Execute(context.Background(), args); err == nil {
			t.Errorf("navigate %q succeeded, want refusal", raw)
		}
	}
	if f.connCount() != 0 {
		t.Fatalf("dialed %d times for refused URLs, want guard before dial", f.connCount())
	}
	out, err := tool.Execute(context.Background(),
		json.RawMessage(`{"action":"navigate","url":"https://example.com/","wait_ms":0}`))
	if err != nil {
		t.Fatalf("navigate public: %v", err)
	}
	if !strings.Contains(out, "example.com") || !strings.Contains(f.joined(), "browsingContext.navigate") {
		t.Fatalf("out=%q calls=%q", out, f.joined())
	}
	if !strings.Contains(f.allParams(), `"wait":"interactive"`) && !strings.Contains(f.allParams(), `"wait": "interactive"`) {
		t.Errorf("navigate must wait for interactive (complete can hang on long-poll pages), params: %s", f.allParams())
	}
}

func TestBrowserSessionClick(t *testing.T) {
	f := newFakeBiDi(t)
	f.evalReply = `{"ok":true,"tag":"button","text":"Save changes","selector":"#save"}`
	tool := sessionTool(f.port(t))
	out, err := tool.Execute(context.Background(),
		json.RawMessage(`{"action":"click","text":"Save changes","expect_origin":"https://example.com","wait_ms":0}`))
	if err != nil {
		t.Fatalf("click by text: %v", err)
	}
	if !strings.Contains(out, "Save changes") {
		t.Fatalf("click out = %q", out)
	}
	if !strings.Contains(f.allParams(), "Save changes") {
		t.Errorf("click script did not carry the text target: %s", f.allParams())
	}

}

func TestBrowserSessionTimeoutBounded(t *testing.T) {
	f := newFakeBiDi(t)
	f.hangOn = "browsingContext.getTree"
	old := browserSessionTimeout
	browserSessionTimeout = 400 * time.Millisecond
	t.Cleanup(func() { browserSessionTimeout = old })
	tool := sessionTool(f.port(t))
	start := time.Now()
	_, err := tool.Execute(context.Background(), json.RawMessage(`{"action":"snapshot"}`))
	if err == nil {
		t.Fatal("hanging BiDi server: want timeout error")
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Fatalf("timeout not bounded: %v", elapsed)
	}
}

func TestBrowserSessionBiDiErrorSurfaced(t *testing.T) {
	f := newFakeBiDi(t)
	f.bidiErr = true
	tool := sessionTool(f.port(t))
	_, err := tool.Execute(context.Background(), json.RawMessage(`{"action":"snapshot"}`))
	if err == nil || !strings.Contains(err.Error(), "no contexts") {
		t.Fatalf("err = %v, want BiDi error message surfaced", err)
	}
}

func TestBrowserSessionInvalidArgs(t *testing.T) {
	f := newFakeBiDi(t)
	tool := sessionTool(f.port(t))
	for _, args := range []string{
		`{"action":"eval"}`,                                 // no arbitrary JS action
		`{"action":"snapshot","engine":"firefox"}`,          // engine selection deleted
		`{"action":"snapshot","context_id":"ctx-2"}`,        // tab selection deleted
		`{"action":"type","selector":"#q","value":"x"}`,     // type needs expect_origin
		`{"action":"screenshot"}`,                           // session screenshot deleted
		`{"action":"click"}`,                                // no target
		`{"action":"click","selector":"#a","text":"x"}`,     // ambiguous target
		`{"action":"navigate"}`,                             // no url
		`{"action":"navigate","url":"http://example.com/"}`, // https-only session navigate
		`{"action":"snapshot","wait_ms":99999}`,             // wait over cap
	} {
		if _, err := tool.Execute(context.Background(), json.RawMessage(args)); err == nil {
			t.Errorf("args %s: want error", args)
		}
	}
	if f.connCount() != 0 {
		t.Fatalf("dialed %d times for invalid args", f.connCount())
	}
}

func TestBrowserSessionBiDiExistingSessionReused(t *testing.T) {
	// Firefox may refuse a second session.new while a BiDi session
	// already exists; the tool must reuse it via getTree, not fail.
	f := newFakeBiDi(t)
	f.sessionNewErr = true
	tool := sessionTool(f.port(t))
	out, err := tool.Execute(context.Background(), json.RawMessage(`{"action":"snapshot"}`))
	if err != nil {
		t.Fatalf("snapshot with existing BiDi session: %v", err)
	}
	if !strings.Contains(out, "Welcome back") {
		t.Fatalf("out = %q", out)
	}
}

func TestBrowserSessionPrivateCurrentPageRefused(t *testing.T) {
	swapResolver(t, publicResolver())
	f := newFakeBiDi(t)
	f.pageURL = "http://127.0.0.1:6060/debug/pprof/"
	tool := sessionTool(f.port(t))
	if _, err := tool.ExecuteResult(context.Background(),
		json.RawMessage(`{"action":"snapshot"}`)); err == nil {
		t.Errorf("snapshot on private page: want refusal")
	}
	if strings.Contains(f.joined(), "script.evaluate") {
		t.Fatalf("private page content was read by snapshot: calls=%q", f.joined())
	}
	// Click compares origin first (N-01 P2): the only evaluate
	// allowed on the private page is the location.href probe —
	// no click/snapshot script — and the refusal leaks neither
	// the private host nor its path.
	_, err := tool.ExecuteResult(context.Background(),
		json.RawMessage(`{"action":"click","selector":"#x","expect_origin":"https://example.com","wait_ms":0}`))
	if err == nil {
		t.Fatalf("click on private page: want refusal")
	}
	for _, banned := range []string{"127.0.0.1", "6060", "pprof"} {
		if strings.Contains(err.Error(), banned) {
			t.Errorf("click refusal leaks %q: %v", banned, err)
		}
	}
	for _, p := range strings.Split(f.allParams(), "\n") {
		if strings.Contains(p, "scrollIntoView") || strings.Contains(p, "passwordGuard") {
			t.Fatalf("click script ran on private page: %s", p)
		}
	}
	// Navigating AWAY to a public page is allowed.
	f.evalReply = testSnapshotJSON
	out, err := tool.Execute(context.Background(),
		json.RawMessage(`{"action":"navigate","url":"https://example.com/","wait_ms":0}`))
	if err != nil {
		t.Fatalf("navigate away from private page: %v", err)
	}
	if !strings.Contains(out, "example.com") {
		t.Fatalf("out = %q", out)
	}
}

// TestBrowserSessionEndsOwnSessionOnly (live check 2026-12-14):
// a session.new that succeeded is ours and must be ended before the
// socket closes, or Firefox refuses every later session.new with
// "Maximum number of active sessions"; a pre-existing session that
// session.new refused (reused via getTree) must never be ended.
func TestBrowserSessionEndsOwnSessionOnly(t *testing.T) {
	f := newFakeBiDi(t)
	tool := sessionTool(f.port(t))
	if _, err := tool.Execute(context.Background(), json.RawMessage(`{"action":"snapshot"}`)); err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	if !strings.Contains(f.joined(), "session.end") {
		t.Errorf("own session not ended: calls=%q", f.joined())
	}

	f2 := newFakeBiDi(t)
	f2.sessionNewErr = true
	tool2 := sessionTool(f2.port(t))
	if _, err := tool2.Execute(context.Background(), json.RawMessage(`{"action":"snapshot"}`)); err != nil {
		t.Fatalf("snapshot with existing session: %v", err)
	}
	if strings.Contains(f2.joined(), "session.end") {
		t.Errorf("ended a session that session.new refused (not ours): calls=%q", f2.joined())
	}
}
