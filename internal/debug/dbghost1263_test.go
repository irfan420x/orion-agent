package debug

import (
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

// dbghost1263: binding 127.0.0.1 does not stop DNS rebinding — an
// attacker hostname rebound to loopback makes the browser treat
// the pprof endpoint as same-origin with the attacker page, so
// profiles become readable cross-site. The mux must refuse any
// non-loopback Host, like controlui's guard. Seam: Start enabled
// on an ephemeral port + real HTTP requests with forged Host.
func TestDebugHostGuard1263(t *testing.T) {
	srv, err := Start(Config{
		Enabled:    true,
		Port:       0,
		PollHealth: func() string { return "poll-ok" },
	})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer srv.Close()

	client := &http.Client{Timeout: 5 * time.Second}
	get := func(path, host string) (int, string) {
		t.Helper()
		req, err := http.NewRequest(http.MethodGet, "http://"+srv.Addr+path, nil)
		if err != nil {
			t.Fatalf("NewRequest: %v", err)
		}
		if host != "" {
			req.Host = host
		}
		resp, err := client.Do(req)
		if err != nil {
			t.Fatalf("GET %s Host %q: %v", path, host, err)
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(body)
	}

	// Rebound / forged hosts: refused on every route, and the
	// profile/health payload must not leak in the refusal.
	for _, host := range []string{
		"evil.example",
		"evil.example:6060",
		"127.0.0.1.evil.example",
		"localhost.evil.example",
		"user@127.0.0.1",
		"[::1]evil.example",
		"127.0.0.1:notaport",
		"127.0.0.1:99999",
		"0.0.0.0",
		"192.168.1.10:6060",
	} {
		for _, path := range []string{"/debug/pprof/", "/debug/poll-health"} {
			code, body := get(path, host)
			if code != http.StatusForbidden {
				t.Errorf("GET %s Host %q = %d, want 403", path, host, code)
			}
			if strings.Contains(body, "poll-ok") || strings.Contains(body, "goroutine") {
				t.Errorf("GET %s Host %q leaked payload in refusal body", path, host)
			}
		}
	}

	// Legitimate loopback hosts keep working (curl / go tool pprof /
	// browser typed URL forms).
	for _, host := range []string{
		"", // default: srv.Addr host:port (127.0.0.1:<port>)
		"127.0.0.1",
		"localhost",
		"localhost:6060",
		"LOCALHOST:6060",
		"[::1]",
		"[::1]:6060",
	} {
		code, body := get("/debug/poll-health", host)
		if code != http.StatusOK || !strings.Contains(body, "poll-ok") {
			t.Errorf("GET /debug/poll-health Host %q = %d body %q, want 200 poll-ok", host, code, body)
		}
	}
	code, _ := get("/debug/pprof/", "localhost")
	if code != http.StatusOK {
		t.Errorf("GET /debug/pprof/ Host localhost = %d, want 200", code)
	}
}
