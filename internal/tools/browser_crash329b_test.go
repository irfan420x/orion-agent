package tools

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// r329 lane B: renderer crash on CDP extract must fail fast with
// evidence, not burn the 20s load timeout into a generic error.

func TestBrowserCrash329bMainSessionSignals(t *testing.T) {
	var c cdpCrash329b
	c.init()
	if !c.signal("", json.RawMessage(`{"status":"crashed","errorCode":133}`)) {
		t.Fatal("main-session crash must signal")
	}
	ev, ok := c.evidence()
	if !ok || !strings.Contains(ev, "renderer crashed") || !strings.Contains(ev, "133") {
		t.Fatalf("evidence = %q ok=%v", ev, ok)
	}
	if strings.Contains(ev, "\n") {
		t.Fatalf("evidence newline: %q", ev)
	}
}

func TestBrowserCrash329bChildSessionIgnored(t *testing.T) {
	var c cdpCrash329b
	c.init()
	if c.signal("child-sess", json.RawMessage(`{"status":"crashed","errorCode":1}`)) {
		t.Fatal("child-target crash must not signal (popup crash != main extraction dead)")
	}
	if _, ok := c.evidence(); ok {
		t.Fatal("no evidence expected for child crash")
	}
}

func TestBrowserCrash329bMalformedStillSignalsGeneric(t *testing.T) {
	var c cdpCrash329b
	c.init()
	if !c.signal("", json.RawMessage(`{bad`)) {
		t.Fatal("malformed crash event still means renderer died; must signal")
	}
	ev, ok := c.evidence()
	if !ok || !strings.Contains(ev, "renderer crashed") {
		t.Fatalf("evidence = %q ok=%v", ev, ok)
	}
	// First crash wins; second must not block or replace.
	if c.signal("", json.RawMessage(`{"status":"killed","errorCode":9}`)) {
		t.Fatal("second crash must not replace first")
	}
	ev2, _ := c.evidence()
	if ev2 != ev {
		t.Fatalf("evidence changed: %q -> %q", ev, ev2)
	}
}

func TestBrowserCrash329bInnocentNoSignal(t *testing.T) {
	var c cdpCrash329b
	c.init()
	if ev, ok := c.evidence(); ok || ev != "" {
		t.Fatalf("innocent evidence = %q ok=%v", ev, ok)
	}
}

func TestBrowserCrash329bExtractFailsFastWithEvidence(t *testing.T) {
	swapResolver(t, publicResolver())
	f := newFakeCDP(t)
	f.crashOnNavigate = true
	tool, _, _, _ := browserToolForTest(t, f)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	start := time.Now()
	_, err := tool.Execute(ctx, json.RawMessage(`{"url":"https://example.com/","wait_ms":0}`))
	if err == nil || !strings.Contains(err.Error(), "renderer crashed") {
		t.Fatalf("err = %v, want renderer-crashed evidence", err)
	}
	if elapsed := time.Since(start); elapsed > 4*time.Second {
		t.Fatalf("crash took %v, want fail-fast not load-timeout burn", elapsed)
	}
	f.mu.Lock()
	methods := strings.Join(f.methods, ",")
	f.mu.Unlock()
	if !strings.Contains(methods, "Inspector.enable") {
		t.Fatalf("methods %q missing Inspector.enable", methods)
	}
}
