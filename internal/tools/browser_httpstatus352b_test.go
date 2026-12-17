package tools

// r352 lane B browser-httpstatus352b: restore of the dropped
// httpstatus300 leg (f777aba4, union306b gate-ready, never
// promoted). The main document's HTTP status must reach the
// extract result, and a headless 401/403/429/5xx (bot wall /
// auth / rate limit / server error) must fall through the auto
// ladder instead of reading as "headless extract worked".
// Plus the union306b named race: awaitStatus300 must not return
// a redirect hop while the final status handler still lags.

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestBrowserExtractReportsHTTPStatus403(t *testing.T) {
	swapResolver(t, publicResolver())
	f := newFakeCDP(t)
	f.docStatuses = []int{403}
	tool, _, _, _ := browserToolForTest(t, f)
	out, err := tool.Execute(context.Background(), json.RawMessage(`{"url":"https://example.com/","wait_ms":0}`))
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	for _, want := range []string{"HTTP status: 403", "error response"} {
		if !strings.Contains(out, want) {
			t.Errorf("output missing %q:\n%s", want, out)
		}
	}
}

func TestBrowserExtractRedirectChainEndsAtFinalStatus(t *testing.T) {
	swapResolver(t, publicResolver())
	f := newFakeCDP(t)
	f.docStatuses = []int{301, 200}
	f.subDocStatus = 500   // subframe Document: must not overwrite main
	f.childDocStatus = 503 // child-session Document: must not overwrite main
	tool, _, _, _ := browserToolForTest(t, f)
	out, err := tool.Execute(context.Background(), json.RawMessage(`{"url":"https://example.com/","wait_ms":0}`))
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if !strings.Contains(out, "HTTP status: 200") {
		t.Errorf("output missing final status 200:\n%s", out)
	}
	if strings.Contains(out, "error response") || strings.Contains(out, "500") || strings.Contains(out, "503") {
		t.Errorf("subframe/child/redirect status leaked into result:\n%s", out)
	}
}

func TestBrowserExtractNoStatusNoStatusLine(t *testing.T) {
	swapResolver(t, publicResolver())
	f := newFakeCDP(t)
	tool, _, _, _ := browserToolForTest(t, f)
	out, err := tool.Execute(context.Background(), json.RawMessage(`{"url":"https://example.com/","wait_ms":0}`))
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if strings.Contains(out, "HTTP status:") {
		t.Errorf("unknown status must print no status line:\n%s", out)
	}
}

func TestBrowserAutoFallsThroughOnHeadless403(t *testing.T) {
	swapResolver(t, publicResolver())
	f := newFakeCDP(t)
	f.docStatuses = []int{403}
	tool, _, _, _ := browserToolForTest(t, f)
	launched := false
	tool.launchURL = func(ctx context.Context, rawURL string) (string, error) {
		launched = true
		return "launched via xdg-open: pid 7", nil
	}
	res, err := tool.ExecuteResult(context.Background(), json.RawMessage(`{"action":"auto","url":"https://example.com/page","wait_ms":0}`))
	if err != nil {
		t.Fatalf("auto: %v", err)
	}
	if !launched {
		t.Error("auto stopped at headless 403; launch chain never tried")
	}
	if strings.Contains(res.Text, "headless extract worked") {
		t.Errorf("auto claimed headless worked on 403:\n%s", res.Text)
	}
	for _, want := range []string{"HTTP 403", "handed the URL to the real-browser launch chain"} {
		if !strings.Contains(res.Text, want) {
			t.Errorf("auto result missing %q:\n%s", want, res.Text)
		}
	}
}

func TestBrowserAuto404StaysTerminalWorked(t *testing.T) {
	swapResolver(t, publicResolver())
	f := newFakeCDP(t)
	f.docStatuses = []int{404}
	tool, _, _, _ := browserToolForTest(t, f)
	tool.launchURL = func(ctx context.Context, rawURL string) (string, error) {
		t.Error("launch chain tried after headless 404; 404 is terminal")
		return "", nil
	}
	res, err := tool.ExecuteResult(context.Background(), json.RawMessage(`{"action":"auto","url":"https://example.com/page","wait_ms":0}`))
	if err != nil {
		t.Fatalf("auto: %v", err)
	}
	for _, want := range []string{"headless extract worked", "HTTP status: 404"} {
		if !strings.Contains(res.Text, want) {
			t.Errorf("auto result missing %q:\n%s", want, res.Text)
		}
	}
}

// TestAwaitStatus300RedirectHopWaitsForFinal pins the union306b
// race: a recorded 301 with the final 403 handler lagging must
// not be returned as the final status.
func TestAwaitStatus300RedirectHopWaitsForFinal(t *testing.T) {
	s := &mainDocStatus300{}
	record := func(status int) {
		s.record(json.RawMessage(fmt.Sprintf(
			`{"frameId":"F","type":"Document","response":{"status":%d}}`, status)))
	}
	record(301)
	go func() {
		time.Sleep(40 * time.Millisecond)
		record(403)
	}()
	if got := s.awaitStatus300(context.Background(), "F", "https://example.com/"); got != 403 {
		t.Errorf("awaitStatus300 = %d, want final 403 (redirect hop returned early)", got)
	}
	// A genuine final 3xx still returns, bounded.
	s2 := &mainDocStatus300{}
	s2.record(json.RawMessage(`{"frameId":"F","type":"Document","response":{"status":304}}`))
	if got := s2.awaitStatus300(context.Background(), "F", "https://example.com/"); got != 304 {
		t.Errorf("awaitStatus300 final 3xx = %d, want 304", got)
	}
	// data: never waits, unknown stays 0.
	if got := (&mainDocStatus300{}).awaitStatus300(context.Background(), "F", "data:text/html,x"); got != 0 {
		t.Errorf("awaitStatus300 data: = %d, want 0", got)
	}
}
