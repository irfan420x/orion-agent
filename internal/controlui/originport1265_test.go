package controlui

import (
	"net/http"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// originport1265: a serialized Origin omits the port only for the
// scheme default (80 for http), so "http://localhost" names a
// port-80 origin, not this UI on its listen port. validOrigin
// used to compare the port only when present, accepting the
// implicit-:80 form while refusing explicit :80 — a page from
// any other local port-80 service passed the Origin layer of
// POST /restart. Non-origin shapes (path/query/fragment, empty
// port) were accepted too. Valid tokens must not rescue them.
func TestRestartOriginDefaultPortRefused1265(t *testing.T) {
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
	for _, origin := range []string{
		"http://localhost",                   // implicit :80, not this UI's port
		"http://127.0.0.1",                   // implicit :80
		"http://[::1]",                       // implicit :80
		"http://localhost:80",                // explicit :80 (already refused, pin)
		"http://127.0.0.1:",                  // empty port junk
		"http://127.0.0.1:" + port + "/x",    // path: not an origin
		"http://127.0.0.1:" + port + "?x=1",  // query: not an origin
		"http://127.0.0.1:" + port + "#frag", // fragment: not an origin
	} {
		if code := post(origin); code != http.StatusForbidden {
			t.Errorf("Origin %q = %d, want 403", origin, code)
		}
	}
	if got := restarts.Load(); got != 0 {
		t.Fatalf("restart fired %d times for refused Origins", got)
	}
	// The exact serialized origin of this UI still passes.
	if code := post("http://127.0.0.1:" + port); code != http.StatusAccepted {
		t.Fatalf("exact Origin = %d, want 202", code)
	}
	deadline := time.Now().Add(2 * time.Second)
	for restarts.Load() < 1 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if got := restarts.Load(); got != 1 {
		t.Fatalf("restarts = %d, want 1 (exact Origin only)", got)
	}
}
