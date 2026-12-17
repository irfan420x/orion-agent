package tools

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// r287: web_fetch must not silently substitute for reading the
// active browser tab. When a browser session action has verified
// the tab URL recently, fetching that same page is refused with
// routing to browser snapshot; innocent fetches are unaffected.
func TestWebFetchActiveTabGuard287(t *testing.T) {
	allowPrivateFetch(t)
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte("<html><head><title>Tab Title</title></head><body>hello page</body></html>"))
	}))
	defer srv.Close()

	tool, err := newWebFetchTool(nil)
	if err != nil {
		t.Fatal(err)
	}
	fetch := func(raw string) (string, error) {
		args, _ := json.Marshal(map[string]string{"url": raw})
		return tool.Execute(context.Background(), args)
	}

	clearActiveTab287()
	t.Cleanup(clearActiveTab287)

	// Innocent fetch with no known active tab: unaffected.
	out, err := fetch(srv.URL + "/page")
	if err != nil || !strings.Contains(out, "hello page") {
		t.Fatalf("no-record fetch = %q, %v; want page text", out, err)
	}

	// Session verified the tab (recorded copy is secret-stripped).
	recordActiveTabAt287(srv.URL+"/page?token=sekret287", "snapshot", time.Now())
	before := hits.Load()
	for _, raw := range []string{srv.URL + "/page", srv.URL + "/page/", srv.URL + "/page?other=1"} {
		out, err := fetch(raw)
		if err == nil {
			t.Fatalf("active-tab fetch %s = %q, nil; want refusal", raw, out)
		}
		msg := err.Error()
		if !strings.Contains(msg, "active browser tab") || !strings.Contains(msg, "snapshot") {
			t.Errorf("refusal for %s = %q; want active-tab + snapshot routing", raw, msg)
		}
		if strings.Contains(msg, "sekret287") {
			t.Errorf("refusal leaked recorded query secret: %q", msg)
		}
	}
	if hits.Load() != before {
		t.Errorf("guarded fetches hit the server %d times; want 0 (refuse before network)", hits.Load()-before)
	}

	// Different page on same origin: innocent, unaffected.
	out, err = fetch(srv.URL + "/other")
	if err != nil || !strings.Contains(out, "hello page") {
		t.Fatalf("different-path fetch = %q, %v; want page text", out, err)
	}

	// Stale record (past freshness window): fail-open, fetch works.
	recordActiveTabAt287(srv.URL+"/page", "snapshot", time.Now().Add(-activeTabFresh287-time.Minute))
	out, err = fetch(srv.URL + "/page")
	if err != nil || !strings.Contains(out, "hello page") {
		t.Fatalf("stale-record fetch = %q, %v; want page text", out, err)
	}
}

func TestWebFetchDescriptionRoutesActiveTab287(t *testing.T) {
	tool, err := newWebFetchTool(nil)
	if err != nil {
		t.Fatal(err)
	}
	d := tool.Description()
	for _, want := range []string{"active browser tab", "snapshot"} {
		if !strings.Contains(d, want) {
			t.Errorf("web_fetch description missing %q routing: %q", want, d)
		}
	}
}
