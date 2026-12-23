// M-E6 (P2-18): minimal localhost control UI — loopback-only,
// opt-in, read-only status/logs with secret redaction, and a
// restart action gated by a per-boot owner token + CSRF token.
package controlui

import (
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func startTestServer(t *testing.T, restart func()) *Server {
	t.Helper()
	srv, err := Start(Config{
		Enabled: true,
		Port:    0, // ephemeral loopback
		Status: func() Status {
			return Status{
				Bot: "@orion_test_bot", Provider: "or-free", Model: "or-free",
				Version: "v-test", StartedAt: time.Now().Add(-90 * time.Minute),
				PollHealth:  "healthy=true rebuilds=0",
				BudgetToday: "1,234 / unlimited (owner chat)",
				SkillsCount: 14,
				RecentUsage: []string{
					"turn usage tokens=10 api_key=sk-abcdefgh12345678",
					"turn usage tokens=20 model=or-free",
				},
			}
		},
		Logs: func() []string {
			return []string{
				"oriond: started token=supersecretvalue123",
				"plain log line <script>alert(1)</script>",
			}
		},
		Restart: restart,
	})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	if srv == nil {
		t.Fatal("Start returned nil server for enabled config")
	}
	t.Cleanup(func() { _ = srv.Close() })
	return srv
}

func get(t *testing.T, url string) (int, http.Header, string) {
	t.Helper()
	resp, err := http.Get(url) //nolint:bodyclose // closed below
	if err != nil {
		t.Fatalf("GET %s: %v", url, err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, resp.Header, string(body)
}

var csrfRe = regexp.MustCompile(`name="csrf_token" value="([0-9a-f]+)"`)

func csrfFrom(t *testing.T, srv *Server) string {
	t.Helper()
	_, _, body := get(t, "http://"+srv.Addr+"/")
	m := csrfRe.FindStringSubmatch(body)
	if m == nil {
		t.Fatalf("status page carries no csrf_token field:\n%s", body)
	}
	return m[1]
}

func TestDisabledListensOnNothing(t *testing.T) {
	srv, err := Start(Config{Enabled: false, Port: 0})
	if err != nil || srv != nil {
		t.Fatalf("disabled Start = (%v, %v), want (nil, nil)", srv, err)
	}
	if _, err := Start(Config{Enabled: true, Port: 70000}); err == nil {
		t.Fatal("out-of-range port accepted")
	}
}

func TestStatusPageLoopbackRedactedWithCSP(t *testing.T) {
	srv := startTestServer(t, func() {})
	if !strings.HasPrefix(srv.Addr, "127.0.0.1:") {
		t.Fatalf("Addr = %q, want loopback 127.0.0.1 bind", srv.Addr)
	}
	if len(srv.BootToken) < 32 {
		t.Fatalf("BootToken length %d, want a long per-boot random token", len(srv.BootToken))
	}
	code, hdr, body := get(t, "http://"+srv.Addr+"/")
	if code != http.StatusOK {
		t.Fatalf("GET / = %d, want 200", code)
	}
	for _, want := range []string{"@orion_test_bot", "or-free", "healthy=true", "1,234", "14", "turn usage tokens=20", "1h30m"} {
		if !strings.Contains(body, want) {
			t.Errorf("status page missing %q", want)
		}
	}
	for _, banned := range []string{"sk-abcdefgh12345678", srv.BootToken, "http://", "https://", "//cdn"} {
		if strings.Contains(body, banned) {
			t.Errorf("status page leaks/references %q", banned)
		}
	}
	if !strings.Contains(body, "[REDACTED]") {
		t.Error("status page does not show redaction marker for the planted secret")
	}
	csp := hdr.Get("Content-Security-Policy")
	for _, want := range []string{"default-src 'none'", "frame-ancestors 'none'", "form-action 'self'"} {
		if !strings.Contains(csp, want) {
			t.Errorf("CSP %q missing %q", csp, want)
		}
	}
	if hdr.Get("X-Content-Type-Options") != "nosniff" || hdr.Get("Cache-Control") != "no-store" {
		t.Errorf("hardening headers missing: %v", hdr)
	}
	// Embedded assets only, served same-origin.
	for _, asset := range []string{"/static/style.css", "/static/app.js"} {
		if code, _, _ := get(t, "http://"+srv.Addr+asset); code != http.StatusOK {
			t.Errorf("GET %s = %d, want 200", asset, code)
		}
	}
	if code, _, _ := get(t, "http://"+srv.Addr+"/config"); code != http.StatusNotFound {
		t.Errorf("GET /config = %d, want 404 (no config editing surface)", code)
	}
}

func TestLogsRedactedAndEscaped(t *testing.T) {
	srv := startTestServer(t, func() {})
	code, _, body := get(t, "http://"+srv.Addr+"/logs")
	if code != http.StatusOK {
		t.Fatalf("GET /logs = %d", code)
	}
	if strings.Contains(body, "supersecretvalue123") || strings.Contains(body, "<script>alert(1)</script>") {
		t.Errorf("logs page leaks secret or unescaped HTML:\n%s", body)
	}
	if !strings.Contains(body, "[REDACTED]") || !strings.Contains(body, "&lt;script&gt;") {
		t.Errorf("logs page missing redaction/escaping:\n%s", body)
	}
}

func TestNonLoopbackHostRefused(t *testing.T) {
	srv := startTestServer(t, func() {})
	req, _ := http.NewRequest(http.MethodGet, "http://"+srv.Addr+"/", nil)
	req.Host = "evil.example.com"
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("DNS-rebinding Host = %d, want 403", resp.StatusCode)
	}
}

func TestRestartRequiresTokenAndCSRF(t *testing.T) {
	restarted := make(chan struct{}, 1)
	srv := startTestServer(t, func() { restarted <- struct{}{} })
	csrf := csrfFrom(t, srv)
	post := func(form url.Values) int {
		resp, err := http.PostForm("http://"+srv.Addr+"/restart", form)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		_, _ = io.Copy(io.Discard, resp.Body)
		return resp.StatusCode
	}
	// No token, wrong token, token without CSRF, CSRF without token.
	for name, form := range map[string]url.Values{
		"empty":         {},
		"wrong token":   {"owner_token": {"wrong"}, "csrf_token": {csrf}},
		"no csrf":       {"owner_token": {srv.BootToken}},
		"wrong csrf":    {"owner_token": {srv.BootToken}, "csrf_token": {"deadbeef"}},
		"csrf as token": {"owner_token": {csrf}, "csrf_token": {csrf}},
		"token as csrf": {"owner_token": {srv.BootToken}, "csrf_token": {srv.BootToken}},
	} {
		if code := post(form); code != http.StatusForbidden {
			t.Errorf("%s: POST /restart = %d, want 403", name, code)
		}
	}
	// GET must never restart.
	if code, _, _ := get(t, "http://"+srv.Addr+"/restart"); code != http.StatusMethodNotAllowed {
		t.Errorf("GET /restart = %d, want 405", code)
	}
	select {
	case <-restarted:
		t.Fatal("restart fired without valid token+CSRF")
	default:
	}
	// Valid token + CSRF works exactly once per POST.
	if code := post(url.Values{"owner_token": {srv.BootToken}, "csrf_token": {csrf}}); code != http.StatusAccepted {
		t.Fatalf("valid POST /restart = %d, want 202", code)
	}
	select {
	case <-restarted:
	case <-time.After(2 * time.Second):
		t.Fatal("restart callback not invoked after valid POST")
	}
}

func TestRestartCrossOriginRefused(t *testing.T) {
	srv := startTestServer(t, func() { t.Error("restart fired cross-origin") })
	csrf := csrfFrom(t, srv)
	form := url.Values{"owner_token": {srv.BootToken}, "csrf_token": {csrf}}
	req, _ := http.NewRequest(http.MethodPost, "http://"+srv.Addr+"/restart", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Origin", "https://evil.example.com")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("cross-origin POST = %d, want 403", resp.StatusCode)
	}
}

// Origin must be exactly this UI's own origin shape: http scheme,
// no userinfo, loopback host, and this server's port (an absent
// port means :80, originport1265). Valid tokens must not rescue
// a bad Origin.
func TestRestartOriginStrictness(t *testing.T) {
	var restarts atomic.Int32
	srv := startTestServer(t, func() { restarts.Add(1) })
	csrf := csrfFrom(t, srv)
	port := srv.Addr[strings.LastIndex(srv.Addr, ":")+1:]
	post := func(origin string) int {
		t.Helper()
		form := url.Values{"owner_token": {srv.BootToken}, "csrf_token": {csrf}}
		req, _ := http.NewRequest(http.MethodPost, "http://"+srv.Addr+"/restart", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("Origin", origin)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		return resp.StatusCode
	}
	refused := []string{
		"http://evil@127.0.0.1",              // userinfo
		"http://evil:pass@127.0.0.1:" + port, // userinfo, right port
		"https://127.0.0.1:" + port,          // wrong scheme
		"http://127.0.0.1:1",                 // loopback, wrong port
		"http://localhost:1",                 // loopback name, wrong port
		"http://[::1]:1",                     // loopback v6, wrong port
		"http://localhost",                   // absent port = :80, not this UI
	}
	for _, origin := range refused {
		if code := post(origin); code != http.StatusForbidden {
			t.Errorf("Origin %q = %d, want 403", origin, code)
		}
	}
	if got := restarts.Load(); got != 0 {
		t.Fatalf("restart fired %d times for refused Origins", got)
	}
	allowed := []string{
		"http://127.0.0.1:" + port,
		"http://localhost:" + port,
		"http://[::1]:" + port,
	}
	for _, origin := range allowed {
		if code := post(origin); code != http.StatusAccepted {
			t.Errorf("Origin %q = %d, want 202", origin, code)
		}
	}
	deadline := time.Now().Add(2 * time.Second)
	for restarts.Load() < int32(len(allowed)) && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if got := restarts.Load(); got != int32(len(allowed)) {
		t.Fatalf("restarts = %d, want %d (one per allowed Origin)", got, len(allowed))
	}
}

func TestLogRingCapsAndFiltersUsage(t *testing.T) {
	ring := NewLogRing(3)
	for _, line := range []string{"a\n", "turn usage tokens=1\n", "b\n", "turn usage tokens=2\n"} {
		if _, err := ring.Write([]byte(line)); err != nil {
			t.Fatal(err)
		}
	}
	lines := ring.Lines()
	if len(lines) != 3 || lines[0] != "turn usage tokens=1" {
		t.Fatalf("ring lines = %v, want last 3", lines)
	}
	usage := ring.RecentUsage(10)
	if len(usage) != 2 || usage[1] != "turn usage tokens=2" {
		t.Fatalf("RecentUsage = %v", usage)
	}
	// Partial writes are buffered until the newline.
	_, _ = ring.Write([]byte("turn usa"))
	if got := ring.RecentUsage(10); len(got) != 2 {
		t.Fatalf("partial line leaked into usage: %v", got)
	}
	_, _ = ring.Write([]byte("ge tokens=3\n"))
	// Cap is 3, so the oldest usage line has been evicted by now.
	if got := ring.RecentUsage(10); len(got) != 2 || got[1] != "turn usage tokens=3" {
		t.Fatalf("completed partial line missing: %v", got)
	}
}

func TestBootTokensDifferPerBoot(t *testing.T) {
	a := startTestServer(t, func() {})
	b := startTestServer(t, func() {})
	if a.BootToken == b.BootToken || a.BootToken == "" {
		t.Fatal("boot tokens must be random per server start")
	}
}
