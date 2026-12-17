package tools

// M-C9c (P2-8c): browser tool — one-shot headless Chromium over
// CDP, config-gated OFF by default. Tests use a fake CDP server
// (real WebSocket frames on loopback) and fake browser binaries —
// no real browser, no visible window, no external network.

import (
	"bufio"
	"context"
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/irfan/orion/internal/permissions"
)

// ---- fake CDP server ---------------------------------------------

type fakeCDP struct {
	srv *httptest.Server

	mu              sync.Mutex
	methods         []string
	verdicts        map[string]string // requestId -> continue|fail
	verdictCh       chan string
	extractJSON     string
	pauseURLs       []string // Fetch.requestPaused events to send after navigate
	fragmentReply   bool     // fragment the Runtime.evaluate reply + ping first
	navError        string
	neverLoad       bool
	contErr328      bool // r328b: error reply to Fetch.continueRequest
	crashOnNavigate bool // r329b: send Inspector.targetCrashed instead of load
	interstitial359 bool // r359: send Page.interstitialShown before load
	windowOpen367   bool // r367: send Page.windowOpen before load
	dlBrowserErr334 bool // r334: error reply to Browser.setDownloadBehavior
	dlPageErr334    bool // r334: error reply to Page.setDownloadBehavior
	// docStatuses (r300, restored r352b): Network.responseReceived
	// Document events for the main frame ("F", the navigate reply
	// frameId), emitted in order before load — a redirect chain
	// is several entries. subDocStatus, when >0, is a Document
	// response on a subframe; childDocStatus, when >0, is a
	// Document response on a child session. Both must be ignored.
	docStatuses    []int
	subDocStatus   int
	childDocStatus int
	// docLoadFail358b (r358b, restored r362): when non-empty, a
	// main-session Network.loadingFailed Document event with
	// this errorText is emitted before load.
	docLoadFail358b string
}

func newFakeCDP(t *testing.T) *fakeCDP {
	t.Helper()
	f := &fakeCDP{
		verdicts:    map[string]string{},
		verdictCh:   make(chan string, 16),
		extractJSON: `{"title":"Example Title","url":"https://example.com/","text":"Hello from the page.\nSecond line.","links":[{"text":"More","href":"https://example.com/more"}]}`,
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/json/list", func(w http.ResponseWriter, r *http.Request) {
		host := r.Host
		fmt.Fprintf(w, `[{"type":"page","url":"about:blank","webSocketDebuggerUrl":"ws://%s/devtools/page/1"}]`, host)
	})
	mux.HandleFunc("/devtools/page/1", f.serveWS)
	f.srv = httptest.NewServer(mux)
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeCDP) port(t *testing.T) int {
	t.Helper()
	u, err := url.Parse(f.srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	p, err := strconv.Atoi(u.Port())
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func (f *fakeCDP) serveWS(w http.ResponseWriter, r *http.Request) {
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
	fmt.Fprintf(rw, "HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: %s\r\n\r\n",
		base64.StdEncoding.EncodeToString(h[:]))
	rw.Flush()
	var writeMu sync.Mutex
	send := func(fin bool, opcode byte, payload []byte) {
		writeMu.Lock()
		defer writeMu.Unlock()
		writeServerFrame(conn, fin, opcode, payload)
	}
	sendJSON := func(v any) {
		b, _ := json.Marshal(v)
		send(true, 0x1, b)
	}
	br := bufio.NewReader(conn)
	for {
		opcode, payload, err := readClientFrame(br)
		if err != nil {
			return
		}
		switch opcode {
		case 0x8: // close
			return
		case 0x9: // ping -> pong
			send(true, 0xA, payload)
			continue
		case 0xA: // pong: recorded so tests can assert the client answered our ping
			f.mu.Lock()
			f.methods = append(f.methods, "pong:"+string(payload))
			f.mu.Unlock()
			continue
		case 0x1:
		default:
			continue
		}
		var msg struct {
			ID     int             `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		if err := json.Unmarshal(payload, &msg); err != nil {
			continue
		}
		f.mu.Lock()
		f.methods = append(f.methods, msg.Method)
		f.mu.Unlock()
		reply := func(result any) {
			sendJSON(map[string]any{"id": msg.ID, "result": result})
		}
		switch msg.Method {
		case "Page.navigate":
			if f.navError != "" {
				reply(map[string]any{"frameId": "F", "errorText": f.navError})
				continue
			}
			reply(map[string]any{"frameId": "F", "loaderId": "L"})
			go func() {
				for _, st := range f.docStatuses {
					sendJSON(map[string]any{
						"method": "Network.responseReceived",
						"params": map[string]any{
							"frameId": "F", "type": "Document",
							"response": map[string]any{"status": st, "url": "https://example.com/"},
						},
					})
				}
				if f.subDocStatus > 0 {
					sendJSON(map[string]any{
						"method": "Network.responseReceived",
						"params": map[string]any{
							"frameId": "SUB", "type": "Document",
							"response": map[string]any{"status": f.subDocStatus, "url": "https://example.com/frame"},
						},
					})
				}
				if f.childDocStatus > 0 {
					sendJSON(map[string]any{
						"method":    "Network.responseReceived",
						"sessionId": "CHILD1",
						"params": map[string]any{
							"frameId": "F", "type": "Document",
							"response": map[string]any{"status": f.childDocStatus, "url": "https://example.com/popup"},
						},
					})
				}
				for i, u := range f.pauseURLs {
					rid := fmt.Sprintf("req-%d", i)
					sendJSON(map[string]any{
						"method": "Fetch.requestPaused",
						"params": map[string]any{
							"requestId": rid,
							"request":   map[string]any{"url": u, "method": "GET"},
						},
					})
					<-f.verdictCh // wait for continue/fail before load
				}
				if f.docLoadFail358b != "" {
					sendJSON(map[string]any{
						"method": "Network.loadingFailed",
						"params": map[string]any{
							"requestId": "doc-1", "type": "Document",
							"errorText": f.docLoadFail358b,
						},
					})
				}
				if f.interstitial359 {
					sendJSON(map[string]any{
						"method": "Page.interstitialShown",
						"params": map[string]any{},
					})
				}
				if f.windowOpen367 {
					sendJSON(map[string]any{
						"method": "Page.windowOpen",
						"params": map[string]any{
							"url":            "https://ads.example/pop?token=SECRET367",
							"windowName":     "pop367",
							"windowFeatures": []string{"width=400"},
							"userGesture":    false,
						},
					})
				}
				if f.crashOnNavigate {
					sendJSON(map[string]any{
						"method": "Inspector.targetCrashed",
						"params": map[string]any{"status": "crashed", "errorCode": 133},
					})
				} else if !f.neverLoad {
					sendJSON(map[string]any{
						"method": "Page.loadEventFired",
						"params": map[string]any{"timestamp": 1.0},
					})
				}
			}()
		case "Page.getFrameTree":
			reply(map[string]any{"frameTree": map[string]any{"frame": map[string]any{"id": "F1"}}})
		case "Page.createIsolatedWorld":
			reply(map[string]any{"executionContextId": 42})
		case "Runtime.evaluate":
			result := map[string]any{"result": map[string]any{"type": "string", "value": f.extractJSON}}
			if f.fragmentReply {
				b, _ := json.Marshal(map[string]any{"id": msg.ID, "result": result})
				half := len(b) / 2
				send(false, 0x1, b[:half])
				send(true, 0x9, []byte("hb")) // ping interleaved mid-message
				send(true, 0x0, b[half:])
			} else {
				reply(result)
			}
		case "Fetch.continueRequest", "Fetch.failRequest":
			if f.contErr328 && msg.Method == "Fetch.continueRequest" {
				sendJSON(map[string]any{"id": msg.ID, "error": map[string]any{"code": -32000, "message": "continue refused"}})
				continue
			}
			var p struct {
				RequestID string `json:"requestId"`
			}
			_ = json.Unmarshal(msg.Params, &p)
			verdict := "continue"
			if msg.Method == "Fetch.failRequest" {
				verdict = "fail"
			}
			f.mu.Lock()
			f.verdicts[p.RequestID] = verdict
			f.mu.Unlock()
			reply(map[string]any{})
			f.verdictCh <- verdict
		case "Browser.setDownloadBehavior", "Page.setDownloadBehavior":
			if (msg.Method == "Browser.setDownloadBehavior" && f.dlBrowserErr334) ||
				(msg.Method == "Page.setDownloadBehavior" && f.dlPageErr334) {
				sendJSON(map[string]any{"id": msg.ID, "error": map[string]any{"code": -32601, "message": "'" + msg.Method + "' wasn't found"}})
				continue
			}
			reply(map[string]any{})
		default:
			reply(map[string]any{})
		}
	}
}

func writeServerFrame(conn net.Conn, fin bool, opcode byte, payload []byte) {
	var hdr []byte
	b0 := opcode
	if fin {
		b0 |= 0x80
	}
	hdr = append(hdr, b0)
	switch n := len(payload); {
	case n < 126:
		hdr = append(hdr, byte(n))
	case n <= 0xffff:
		hdr = append(hdr, 126, byte(n>>8), byte(n))
	default:
		hdr = append(hdr, 127)
		var ext [8]byte
		binary.BigEndian.PutUint64(ext[:], uint64(n))
		hdr = append(hdr, ext[:]...)
	}
	conn.Write(hdr)
	conn.Write(payload)
}

func readClientFrame(br *bufio.Reader) (byte, []byte, error) {
	b0, err := br.ReadByte()
	if err != nil {
		return 0, nil, err
	}
	b1, err := br.ReadByte()
	if err != nil {
		return 0, nil, err
	}
	opcode := b0 & 0x0f
	masked := b1&0x80 != 0
	length := uint64(b1 & 0x7f)
	switch length {
	case 126:
		var ext [2]byte
		if _, err := io.ReadFull(br, ext[:]); err != nil {
			return 0, nil, err
		}
		length = uint64(binary.BigEndian.Uint16(ext[:]))
	case 127:
		var ext [8]byte
		if _, err := io.ReadFull(br, ext[:]); err != nil {
			return 0, nil, err
		}
		length = binary.BigEndian.Uint64(ext[:])
	}
	var mask [4]byte
	if masked {
		if _, err := io.ReadFull(br, mask[:]); err != nil {
			return 0, nil, err
		}
	}
	payload := make([]byte, length)
	if _, err := io.ReadFull(br, payload); err != nil {
		return 0, nil, err
	}
	if masked {
		for i := range payload {
			payload[i] ^= mask[i%4]
		}
	}
	return opcode, payload, nil
}

// ---- helpers ------------------------------------------------------

type fakeResolver map[string][]net.IP

func (r fakeResolver) LookupIP(ctx context.Context, network, host string) ([]net.IP, error) {
	if ips, ok := r[host]; ok {
		return ips, nil
	}
	return nil, fmt.Errorf("no such host %q", host)
}

func swapResolver(t *testing.T, r ipResolver) {
	t.Helper()
	old := fetchResolver
	fetchResolver = r
	t.Cleanup(func() { fetchResolver = old })
}

// browserToolForTest builds an enabled tool whose browser launch is
// the fake CDP server. starts counts launches; closed records the
// process close. HOME/XDG point at a temp dir so the throwaway
// profile lands there and its cleanup is assertable.
func browserToolForTest(t *testing.T, f *fakeCDP) (tool *browserTool, starts *int, closed *bool, cacheDir string) {
	t.Helper()
	home := t.TempDir()
	cacheDir = filepath.Join(home, "cache")
	t.Setenv("HOME", home)
	t.Setenv("XDG_CACHE_HOME", cacheDir)
	// Binary "sh" exists in PATH; start is injected, never exec'd.
	tool, err := newBrowserTool(BrowserDeps{Enabled: true, Binary: "sh"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	n, c := 0, false
	tool.start = func(ctx context.Context, binary, profileDir string, noSandbox bool) (*browserProcess, error) {
		n++
		if _, err := os.Stat(profileDir); err != nil {
			return nil, fmt.Errorf("profile dir missing at launch: %w", err)
		}
		return &browserProcess{
			port:  f.port(t),
			close: func() error { c = true; return nil },
		}, nil
	}
	return tool, &n, &c, cacheDir
}

func publicResolver() fakeResolver {
	return fakeResolver{
		"example.com":    {net.ParseIP("93.184.216.34")},
		"cdn.example":    {net.ParseIP("93.184.216.35")},
		"localhost":      {net.ParseIP("127.0.0.1")},
		"rebind.example": {net.ParseIP("93.184.216.36"), net.ParseIP("10.0.0.5")},
	}
}

// ---- tests --------------------------------------------------------

func TestBrowserGatedOffByDefault(t *testing.T) {
	tool, err := newBrowserTool(BrowserDeps{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	started := false
	tool.start = func(ctx context.Context, binary, profileDir string, noSandbox bool) (*browserProcess, error) {
		started = true
		return nil, fmt.Errorf("must not launch")
	}
	_, err = tool.Execute(context.Background(), json.RawMessage(`{"url":"https://example.com/"}`))
	if err == nil || !strings.Contains(err.Error(), "not configured") {
		t.Fatalf("Execute gated off err = %v, want not configured", err)
	}
	if started {
		t.Fatal("browser launched while gated off, want zero launches")
	}
	reg := fullTestRegistry(t)
	got, ok := reg.Get("browser")
	if !ok {
		t.Fatal("browser not in default registry")
	}
	if rc := got.(RiskClasser).RiskClass(); rc != permissions.ClassDestructive {
		t.Fatalf("RiskClass = %v, want ClassDestructive (exec + network + JS)", rc)
	}
	for _, def := range reg.CoreDefinitions() {
		if def.Name == "browser" {
			t.Fatal("browser leaked into core definitions, want deferred")
		}
	}
	found := false
	for _, def := range reg.DeferredDefinitions() {
		if def.Name == "browser" {
			found = true
		}
	}
	if !found {
		t.Fatal("browser not in deferred definitions")
	}
	if !externalContentTools["browser"] {
		t.Fatal("browser result must be delimited as external content")
	}
}

func TestBrowserNavigateExtract(t *testing.T) {
	swapResolver(t, publicResolver())
	f := newFakeCDP(t)
	tool, starts, closed, cacheDir := browserToolForTest(t, f)
	out, err := tool.Execute(context.Background(), json.RawMessage(`{"url":"https://example.com/","wait_ms":0}`))
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	for _, want := range []string{"Example Title", "Hello from the page.", "Second line.", "https://example.com/more"} {
		if !strings.Contains(out, want) {
			t.Fatalf("output missing %q:\n%s", want, out)
		}
	}
	if *starts != 1 || !*closed {
		t.Fatalf("starts=%d closed=%v, want 1/true (one-shot, always reaped)", *starts, *closed)
	}
	// Throwaway profile removed after the call.
	left, _ := filepath.Glob(filepath.Join(cacheDir, "orion", "browser-profile-*"))
	if len(left) != 0 {
		t.Fatalf("profile dirs left behind: %v", left)
	}
	f.mu.Lock()
	methods := strings.Join(f.methods, ",")
	f.mu.Unlock()
	for _, want := range []string{"Page.enable", "Fetch.enable", "Page.navigate", "Runtime.evaluate"} {
		if !strings.Contains(methods, want) {
			t.Fatalf("CDP methods %q missing %s", methods, want)
		}
	}
}

func TestBrowserFragmentedReplyAndPing(t *testing.T) {
	swapResolver(t, publicResolver())
	f := newFakeCDP(t)
	f.fragmentReply = true
	tool, _, _, _ := browserToolForTest(t, f)
	out, err := tool.Execute(context.Background(), json.RawMessage(`{"url":"https://example.com/","wait_ms":0}`))
	if err != nil {
		t.Fatalf("Execute with fragmented WS reply: %v", err)
	}
	if !strings.Contains(out, "Hello from the page.") {
		t.Fatalf("output = %q", out)
	}
	// The client must have answered the interleaved ping with a pong.
	deadline := time.Now().Add(2 * time.Second)
	for {
		f.mu.Lock()
		joined := strings.Join(f.methods, ",")
		f.mu.Unlock()
		if strings.Contains(joined, "pong:hb") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("no pong recorded; methods=%q", joined)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestBrowserSSRFBlocksBeforeLaunch(t *testing.T) {
	swapResolver(t, publicResolver())
	cases := []string{
		"file:///etc/passwd",
		"ftp://example.com/x",
		"http://127.0.0.1:6060/debug/pprof/",
		"http://[::1]/",
		"http://10.0.0.5/admin",
		"http://192.168.1.1/",
		"http://169.254.169.254/latest/meta-data/",
		"http://localhost:8791/v1/models",
		"https://rebind.example/", // one public + one private answer
		"https://user:pass@example.com/",
		"data:image/png;base64,iVBORw0KGgo=",
		"javascript:alert(1)",
		"chrome://settings",
		"not a url",
		"",
	}
	for _, raw := range cases {
		f := newFakeCDP(t)
		tool, starts, _, _ := browserToolForTest(t, f)
		args, _ := json.Marshal(map[string]string{"url": raw})
		_, err := tool.Execute(context.Background(), args)
		if err == nil {
			t.Errorf("url %q: Execute succeeded, want refusal", raw)
		}
		if *starts != 0 {
			t.Errorf("url %q: browser launched %d times, want 0 (guard before launch)", raw, *starts)
		}
	}
}

func TestBrowserSubresourceSSRFInterception(t *testing.T) {
	swapResolver(t, publicResolver())
	f := newFakeCDP(t)
	f.pauseURLs = []string{
		"http://127.0.0.1:6060/debug/pprof/", // daemon's own service: block
		"https://cdn.example/app.js",         // public subresource: allow
		"file:///etc/passwd",                 // block
		"data:image/png;base64,AAAA",         // inline data: allow
	}
	tool, _, _, _ := browserToolForTest(t, f)
	out, err := tool.Execute(context.Background(), json.RawMessage(`{"url":"https://example.com/","wait_ms":0}`))
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if !strings.Contains(out, "Hello from the page.") {
		t.Fatalf("output = %q", out)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	want := map[string]string{"req-0": "fail", "req-1": "continue", "req-2": "fail", "req-3": "continue"}
	for rid, verdict := range want {
		if f.verdicts[rid] != verdict {
			t.Errorf("verdict[%s] = %q, want %q (all: %v)", rid, f.verdicts[rid], verdict, f.verdicts)
		}
	}
}

func TestBrowserDataURL(t *testing.T) {
	// data:text/html is model-supplied markup in an opaque origin:
	// no network, no file access. It is also the offline proof path.
	f := newFakeCDP(t)
	tool, starts, _, _ := browserToolForTest(t, f)
	out, err := tool.Execute(context.Background(),
		json.RawMessage(`{"url":"data:text/html,<title>Hi</title><p>inline</p>","wait_ms":0}`))
	if err != nil {
		t.Fatalf("Execute data URL: %v", err)
	}
	if *starts != 1 || !strings.Contains(out, "Hello from the page.") {
		t.Fatalf("starts=%d out=%q", *starts, out)
	}
}

func TestBrowserNavigateErrorAndLoadTimeout(t *testing.T) {
	swapResolver(t, publicResolver())
	// Navigation errorText surfaces as a tool error, process closed.
	f := newFakeCDP(t)
	f.navError = "net::ERR_NAME_NOT_RESOLVED"
	tool, _, closed, _ := browserToolForTest(t, f)
	_, err := tool.Execute(context.Background(), json.RawMessage(`{"url":"https://example.com/","wait_ms":0}`))
	if err == nil || !strings.Contains(err.Error(), "ERR_NAME_NOT_RESOLVED") {
		t.Fatalf("err = %v, want navigation error surfaced", err)
	}
	if !*closed {
		t.Fatal("browser not closed after navigation error")
	}
	// Load event never fires: extraction still attempted after the
	// (shrunk) navigation wait, and the result says so.
	old := browserNavTimeout
	browserNavTimeout = 300 * time.Millisecond
	t.Cleanup(func() { browserNavTimeout = old })
	f2 := newFakeCDP(t)
	f2.neverLoad = true
	tool2, _, closed2, _ := browserToolForTest(t, f2)
	start := time.Now()
	out, err := tool2.Execute(context.Background(), json.RawMessage(`{"url":"https://example.com/","wait_ms":0}`))
	if err != nil {
		t.Fatalf("Execute load-timeout: %v", err)
	}
	if time.Since(start) > 5*time.Second {
		t.Fatalf("load timeout not bounded: %v", time.Since(start))
	}
	if !strings.Contains(out, "Hello from the page.") || !strings.Contains(strings.ToLower(out), "load") {
		t.Fatalf("output should carry content + load-timeout note:\n%s", out)
	}
	if !*closed2 {
		t.Fatal("browser not closed after load timeout")
	}
}

func TestBrowserExtractionCaps(t *testing.T) {
	swapResolver(t, publicResolver())
	f := newFakeCDP(t)
	long := strings.Repeat("word ", 4000) // 20000 chars
	extract, _ := json.Marshal(map[string]any{
		"title": strings.Repeat("T", 500),
		"url":   "https://example.com/",
		"text":  long,
		"links": []map[string]string{{"text": "x", "href": "https://example.com/"}},
	})
	f.extractJSON = string(extract)
	tool, _, _, _ := browserToolForTest(t, f)
	out, err := tool.Execute(context.Background(), json.RawMessage(`{"url":"https://example.com/","wait_ms":0,"max_chars":1000}`))
	if err != nil {
		t.Fatal(err)
	}
	if len(out) > 4000 {
		t.Fatalf("output %d bytes, want capped near max_chars=1000", len(out))
	}
	if !strings.Contains(strings.ToLower(out), "truncated") {
		t.Fatalf("truncation not reported:\n%s", out[:500])
	}
	// Invalid args rejected before launch.
	tool2, starts2, _, _ := browserToolForTest(t, f)
	for _, args := range []string{
		`{"url":"https://example.com/","max_chars":-1}`,
		`{"url":"https://example.com/","wait_ms":999999}`,
		`{"url":123}`,
	} {
		if _, err := tool2.Execute(context.Background(), json.RawMessage(args)); err == nil {
			t.Errorf("args %s: want invalid_args error", args)
		}
	}
	if *starts2 != 0 {
		t.Fatal("browser launched for invalid args")
	}
}

// TestBrowserLaunchTimeoutReapsProcess uses the REAL launcher with a
// fake binary that sleeps forever and never writes DevToolsActivePort:
// the launch must time out bounded, the process group must be dead
// afterwards (no orphan), and the profile dir removed.
func TestBrowserLaunchTimeoutReapsProcess(t *testing.T) {
	swapResolver(t, publicResolver())
	dir := t.TempDir()
	pidFile := filepath.Join(dir, "pid")
	script := filepath.Join(dir, "fake-chromium")
	body := "#!/bin/sh\necho $$ > " + pidFile + "\n# record argv for the headless/profile assertions\nprintf '%s\\n' \"$@\" > " + filepath.Join(dir, "argv.txt") + "\nsleep 60\n"
	if err := os.WriteFile(script, []byte(body), 0o700); err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	cacheDir := filepath.Join(home, "cache")
	t.Setenv("HOME", home)
	t.Setenv("XDG_CACHE_HOME", cacheDir)
	t.Setenv("DISPLAY", ":99") // must not reach the child: headless only
	old := browserLaunchTimeout
	browserLaunchTimeout = 800 * time.Millisecond
	t.Cleanup(func() { browserLaunchTimeout = old })

	tool, err := newBrowserTool(BrowserDeps{Enabled: true, Binary: script}, nil)
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	_, err = tool.Execute(context.Background(), json.RawMessage(`{"url":"https://example.com/","wait_ms":0}`))
	if err == nil {
		t.Fatal("Execute succeeded with a browser that never opens CDP, want timeout error")
	}
	if elapsed := time.Since(start); elapsed > 10*time.Second {
		t.Fatalf("launch timeout not bounded: %v", elapsed)
	}
	// argv: headless mandatory, throwaway profile, loopback CDP port 0.
	argvRaw, rerr := os.ReadFile(filepath.Join(dir, "argv.txt"))
	if rerr != nil {
		t.Fatalf("fake browser never ran: %v", rerr)
	}
	argv := string(argvRaw)
	for _, want := range []string{"--headless", "--remote-debugging-address=127.0.0.1", "--remote-debugging-port=0", "--user-data-dir="} {
		if !strings.Contains(argv, want) {
			t.Errorf("argv missing %q:\n%s", want, argv)
		}
	}
	if strings.Contains(argv, "--no-sandbox") {
		t.Errorf("argv contains --no-sandbox without config opt-in:\n%s", argv)
	}
	// Process reaped: pid from the script must be dead.
	pidRaw, rerr := os.ReadFile(pidFile)
	if rerr != nil {
		t.Fatal(rerr)
	}
	pid, _ := strconv.Atoi(strings.TrimSpace(string(pidRaw)))
	deadline := time.Now().Add(3 * time.Second)
	for {
		proc, ferr := os.FindProcess(pid)
		alive := ferr == nil && proc.Signal(syscall.Signal(0)) == nil
		if !alive {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("fake browser pid %d still alive after timeout (orphan)", pid)
		}
		time.Sleep(50 * time.Millisecond)
	}
	left, _ := filepath.Glob(filepath.Join(cacheDir, "orion", "browser-profile-*"))
	if len(left) != 0 {
		t.Fatalf("profile dirs left behind: %v", left)
	}
}

func TestBrowserMissingBinary(t *testing.T) {
	swapResolver(t, publicResolver())
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CACHE_HOME", filepath.Join(home, "cache"))
	tool, err := newBrowserTool(BrowserDeps{Enabled: true, Binary: "orion-no-such-browser-xyz"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	_, err = tool.Execute(context.Background(), json.RawMessage(`{"url":"https://example.com/","wait_ms":0}`))
	if err == nil || !strings.Contains(err.Error(), "not found") {
		t.Fatalf("err = %v, want binary-not-found guidance", err)
	}
}
