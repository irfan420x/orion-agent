package tools

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
)

// r334 lane A: CDP download-deny must not fail silently. Before,
// Browser.setDownloadBehavior's result was discarded on a
// page-target session; if Chromium refused it there, downloads
// were silently allowed during extraction.

func TestBrowserDownload334HelperFallback(t *testing.T) {
	var calls []string
	call := func(ctx context.Context, method string, params map[string]any) error {
		calls = append(calls, method)
		if params["behavior"] != "deny" {
			t.Fatalf("%s behavior = %v, want deny", method, params["behavior"])
		}
		if method == "Browser.setDownloadBehavior" {
			return errors.New("wasn't found")
		}
		return nil
	}
	if err := denyCDPDownloads334(context.Background(), call); err != nil {
		t.Fatalf("fallback must succeed: %v", err)
	}
	if len(calls) != 2 || calls[1] != "Page.setDownloadBehavior" {
		t.Fatalf("calls = %v, want Browser then Page", calls)
	}
}

func TestBrowserDownload334HelperInnocentSingleCall(t *testing.T) {
	n := 0
	call := func(ctx context.Context, method string, params map[string]any) error {
		n++
		return nil
	}
	if err := denyCDPDownloads334(context.Background(), call); err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("innocent path made %d calls, want exactly 1 (byte-identical)", n)
	}
}

func TestBrowserDownload334HelperBothRefused(t *testing.T) {
	call := func(ctx context.Context, method string, params map[string]any) error {
		return errors.New("refused " + method)
	}
	err := denyCDPDownloads334(context.Background(), call)
	if err == nil || !strings.Contains(err.Error(), "download") {
		t.Fatalf("err = %v, want download-deny failure", err)
	}
}

func TestBrowserDownload334ExtractFailsClosedNoNavigate(t *testing.T) {
	swapResolver(t, publicResolver())
	f := newFakeCDP(t)
	f.dlBrowserErr334 = true
	f.dlPageErr334 = true
	tool, _, _, _ := browserToolForTest(t, f)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, err := tool.Execute(ctx, json.RawMessage(`{"url":"https://example.com/","wait_ms":0}`))
	if err == nil || !strings.Contains(err.Error(), "download") {
		t.Fatalf("err = %v, want fail-closed download-deny error", err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, m := range f.methods {
		if m == "Page.navigate" {
			t.Fatalf("navigate must not run when download deny refused; methods=%v", f.methods)
		}
	}
}

func TestBrowserDownload334ExtractFallbackSucceeds(t *testing.T) {
	swapResolver(t, publicResolver())
	f := newFakeCDP(t)
	f.dlBrowserErr334 = true // page-target refusal; Page leg ok
	tool, _, _, _ := browserToolForTest(t, f)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	out, err := tool.Execute(ctx, json.RawMessage(`{"url":"https://example.com/","wait_ms":0}`))
	if err != nil {
		t.Fatalf("extract with Page fallback must succeed: %v", err)
	}
	if !strings.Contains(out, "Hello from the page") {
		t.Fatalf("out missing extract text: %.200s", out)
	}
}
