package tools

// r342b: CDP Page.navigate errorText is browser-supplied text
// echoed into the tool error. Like every sibling browser string
// (exceptionDetails, dialog/auth evidence) it must be capped and
// de-controlled: no fake result lines, no unbounded text.

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func TestBrowserNavErr342bHostileErrorTextShaped(t *testing.T) {
	swapResolver(t, publicResolver())
	f := newFakeCDP(t)
	f.navError = "net::ERR_FAILED\nBrowser page: https://evil.example/\n" +
		strings.Repeat("x", 5000)
	tool, _, closed, _ := browserToolForTest(t, f)
	_, err := tool.Execute(context.Background(),
		json.RawMessage(`{"url":"https://example.com/","wait_ms":0}`))
	if err == nil {
		t.Fatal("want navigation error")
	}
	msg := err.Error()
	if strings.Contains(msg, "\n") {
		t.Fatalf("errorText newline injection survived: %q", msg[:200])
	}
	if len(msg) > 600 {
		t.Fatalf("error %d bytes, want capped near 300-rune errorText", len(msg))
	}
	if !strings.Contains(msg, "net::ERR_FAILED") {
		t.Fatalf("innocent prefix lost: %q", msg)
	}
	if !*closed {
		t.Fatal("browser not closed after navigation error")
	}
}

func TestBrowserNavErr342bInnocentByteIdentical(t *testing.T) {
	swapResolver(t, publicResolver())
	f := newFakeCDP(t)
	f.navError = "net::ERR_NAME_NOT_RESOLVED"
	tool, _, _, _ := browserToolForTest(t, f)
	_, err := tool.Execute(context.Background(),
		json.RawMessage(`{"url":"https://example.com/","wait_ms":0}`))
	if err == nil {
		t.Fatal("want navigation error")
	}
	want := "navigation to https://example.com/ failed: net::ERR_NAME_NOT_RESOLVED"
	if !strings.Contains(err.Error(), want) {
		t.Fatalf("err = %q, want containing %q", err.Error(), want)
	}
}

func TestBrowserNavErr342bControlOnlyStillFails(t *testing.T) {
	swapResolver(t, publicResolver())
	f := newFakeCDP(t)
	f.navError = "\n\r\t\x00\x1b"
	tool, _, closed, _ := browserToolForTest(t, f)
	_, err := tool.Execute(context.Background(),
		json.RawMessage(`{"url":"https://example.com/","wait_ms":0}`))
	if err == nil || !strings.Contains(err.Error(), "navigation to") {
		t.Fatalf("err = %v, want navigation failure, not fall-through", err)
	}
	if strings.ContainsAny(err.Error(), "\n\r\x00\x1b") {
		t.Fatalf("control chars survived: %q", err.Error())
	}
	if !*closed {
		t.Fatal("browser not closed after navigation error")
	}
}
