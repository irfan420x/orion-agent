package tools

// Slice 213 (Vega/Muse 3 audit P0-1): AccessMode must reach the
// browser session, web_fetch/web_search and the desktop
// input/screenshot/ground constructors. Full mode is the main user:
// it may open/fetch its own router/localhost. Default mode refusals
// are unchanged, and credential-field / scheme / embedded-credential
// refusals stay in both modes.

import (
	"context"
	"encoding/json"
	"net"
	"strings"
	"testing"

	"github.com/irfan/orion/internal/accessmode"
)

func accessModeSessionTool(mode accessmode.Mode) *browserTool {
	tool, err := newBrowserTool(BrowserDeps{
		Enabled: true, Binary: "sh",
		SessionEnabled: true, BiDiPort: 1,
		AccessMode: mode,
	}, nil)
	if err != nil {
		panic(err)
	}
	return tool
}

func TestAccessMode213SessionNavigatePrivateFullOnly(t *testing.T) {
	swapResolver(t, fakeResolver{
		"example.com": {net.ParseIP("93.184.216.34")},
		"nas.lan":     {net.ParseIP("192.168.1.50")},
		"localhost":   {net.ParseIP("127.0.0.1")},
	})
	full := accessModeSessionTool(accessmode.Full)
	def := accessModeSessionTool(accessmode.Default)
	for _, raw := range []string{
		"http://192.168.1.1/", "http://localhost:8080/admin",
		"https://10.0.0.5/", "http://nas.lan/", "http://127.0.0.1:6060/",
		"https://example.com/",
	} {
		if err := full.checkSessionNavigateURL(context.Background(), raw); err != nil {
			t.Errorf("full navigate %q = %v, want allowed (main user)", raw, err)
		}
	}
	for _, raw := range []string{
		"http://192.168.1.1/", "http://localhost:8080/admin",
		"https://10.0.0.5/", "http://nas.lan/", "http://127.0.0.1:6060/",
		"http://example.com/", // default session stays https-only
	} {
		if err := def.checkSessionNavigateURL(context.Background(), raw); err == nil {
			t.Errorf("default navigate %q allowed, want refusal (unchanged)", raw)
		}
	}
	// Scheme / credential refusals stay in full mode too.
	for _, raw := range []string{
		"file:///etc/passwd", "data:text/html,hi",
		"https://user:pass@example.com/", "http://0.0.0.0/",
	} {
		if err := full.checkSessionNavigateURL(context.Background(), raw); err == nil {
			t.Errorf("full navigate %q allowed, want refusal kept", raw)
		}
	}
}

func TestAccessMode213ReadablePagePrivateFullOnly(t *testing.T) {
	swapResolver(t, fakeResolver{
		"example.com": {net.ParseIP("93.184.216.34")},
		"nas.local":   {net.ParseIP("192.168.1.50")},
	})
	full := accessModeSessionTool(accessmode.Full)
	def := accessModeSessionTool(accessmode.Default)
	for _, raw := range []string{
		"http://192.168.1.1/", "http://localhost:8080/", "http://nas.local/",
	} {
		if err := full.checkReadablePage(context.Background(), raw); err != nil {
			t.Errorf("full readable %q = %v, want allowed", raw, err)
		}
		if err := def.checkReadablePage(context.Background(), raw); err == nil {
			t.Errorf("default readable %q allowed, want refusal (unchanged)", raw)
		}
	}
	for _, raw := range []string{"file:///etc/passwd", "https://user:pass@example.com/", ""} {
		if err := full.checkReadablePage(context.Background(), raw); err == nil {
			t.Errorf("full readable %q allowed, want refusal kept", raw)
		}
	}
}

func TestAccessMode213SessionGuardInterceptionPrivateFullOnly(t *testing.T) {
	swapResolver(t, publicResolver())
	full := accessModeSessionTool(accessmode.Full)
	def := accessModeSessionTool(accessmode.Default)
	if err := full.sessionGuard().checkRequestURL(context.Background(), "http://192.168.1.1/app.js"); err != nil {
		t.Errorf("full session subresource private = %v, want allowed", err)
	}
	if err := def.sessionGuard().checkRequestURL(context.Background(), "http://192.168.1.1/app.js"); err == nil {
		t.Error("default session subresource private allowed, want refusal (unchanged)")
	}
	// Extract guard stays strict in both modes (throwaway profile).
	if err := newBrowserGuard(nil).checkRequestURL(context.Background(), "http://192.168.1.1/app.js"); err == nil {
		t.Error("extract guard allowed private, want refusal kept")
	}
}

func TestAccessMode213AutoPrivateFallsThroughOnlyInFull(t *testing.T) {
	swapResolver(t, publicResolver())
	for _, tc := range []struct {
		mode       accessmode.Mode
		wantLaunch bool
	}{
		{accessmode.Full, true},
		{accessmode.Default, false},
	} {
		bt, err := newBrowserTool(BrowserDeps{
			Enabled: true, Binary: "/nonexistent/chrome", AccessMode: tc.mode,
		}, nil)
		if err != nil {
			t.Fatal(err)
		}
		called := false
		bt.launchURL = func(ctx context.Context, rawURL string) (string, error) {
			called = true
			return "launched via xdg-open: pid 42", nil
		}
		_, err = bt.ExecuteResult(context.Background(),
			json.RawMessage(`{"action":"auto","url":"http://192.168.1.1/"}`))
		if called != tc.wantLaunch {
			t.Errorf("mode %s auto private: launch called=%v want %v (err=%v)",
				tc.mode, called, tc.wantLaunch, err)
		}
	}
	// A scheme refusal stays terminal even in full mode.
	bt, err := newBrowserTool(BrowserDeps{
		Enabled: true, Binary: "/nonexistent/chrome", AccessMode: accessmode.Full,
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	called := false
	bt.launchURL = func(ctx context.Context, rawURL string) (string, error) {
		called = true
		return "launched", nil
	}
	if _, err := bt.ExecuteResult(context.Background(),
		json.RawMessage(`{"action":"auto","url":"file:///etc/passwd"}`)); err == nil || called {
		t.Errorf("full auto file: err=%v launchCalled=%v, want terminal refusal", err, called)
	}
}

func TestAccessMode213WebFetchPrivateFullOnly(t *testing.T) {
	swapResolver(t, fakeResolver{
		"nas.lan": {net.ParseIP("192.168.1.50")},
	})
	full := &webFetchTool{mode: accessmode.Full}
	def := &webFetchTool{mode: accessmode.Default}
	if err := full.session().resolveHost(context.Background(), "192.168.1.1"); err != nil {
		t.Errorf("full web_fetch private literal = %v, want allowed", err)
	}
	if err := full.session().resolveHost(context.Background(), "nas.lan"); err != nil {
		t.Errorf("full web_fetch private host = %v, want allowed", err)
	}
	if err := def.session().resolveHost(context.Background(), "192.168.1.1"); err == nil {
		t.Error("default web_fetch private literal allowed, want refusal (unchanged)")
	}
	if err := def.session().resolveHost(context.Background(), "nas.lan"); err == nil {
		t.Error("default web_fetch private host allowed, want refusal (unchanged)")
	}
	// Unspecified stays refused even in full mode.
	if err := full.session().resolveHost(context.Background(), "0.0.0.0"); err == nil {
		t.Error("full web_fetch 0.0.0.0 allowed, want refusal kept")
	}
	// web_search backends stay public-only even in full mode.
	search := &webSearchTool{mode: accessmode.Full}
	if err := search.session().resolveHost(context.Background(), "192.168.1.1"); err == nil {
		t.Error("full web_search session allowed private, want public-only kept")
	}
}

func TestAccessMode213FactoryPlumbing(t *testing.T) {
	reg, err := DefaultRegistryWithDeps(ToolDeps{
		AccessMode: accessmode.Full,
		Browser:    BrowserDeps{Enabled: true, SessionEnabled: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	get := func(name string) Tool {
		tool, ok := reg.Get(name)
		if !ok {
			t.Fatalf("tool %q not registered", name)
		}
		return tool
	}
	if bt := get("browser").(*browserTool); !bt.deps.AccessMode.Full() {
		t.Errorf("browser mode = %q, want full", bt.deps.AccessMode)
	}
	if wt := get("web_fetch").(*webFetchTool); !wt.mode.Full() {
		t.Errorf("web_fetch mode = %q, want full", wt.mode)
	}
	if wt := get("web_search").(*webSearchTool); !wt.mode.Full() {
		t.Errorf("web_search mode = %q, want full", wt.mode)
	}
	if it := get("input").(*inputTool); !it.mode.Full() || !it.ground.mode.Full() || !it.shot.mode.Full() {
		t.Errorf("input modes = %q/%q/%q, want full incl. embedded",
			it.mode, it.ground.mode, it.shot.mode)
	}
	if st := get("screenshot").(*screenshotTool); !st.mode.Full() {
		t.Errorf("screenshot mode = %q, want full", st.mode)
	}
	if gt := get("ground").(*groundTool); !gt.mode.Full() || !gt.shot.mode.Full() {
		t.Errorf("ground modes = %q/%q, want full incl. embedded shot", gt.mode, gt.shot.mode)
	}
	// Zero deps stay default (secure).
	reg2, err := DefaultRegistryWithDeps(ToolDeps{})
	if err != nil {
		t.Fatal(err)
	}
	tool, _ := reg2.Get("web_fetch")
	if wt := tool.(*webFetchTool); wt.mode.Full() {
		t.Error("zero-deps web_fetch must stay default")
	}
	tool, _ = reg2.Get("input")
	if it := tool.(*inputTool); it.mode.Full() {
		t.Error("zero-deps input must stay default")
	}
}

func TestAccessMode213PasswordClickRefusalKeptInFull(t *testing.T) {
	// The click script's credential guard is mode-independent: the
	// script the session evaluates must still refuse credential targets/forms (r384).
	if !strings.Contains(browserSnapshotScriptForMode(accessmode.Full), "const allowPrivatePage = true;") {
		t.Error("full snapshot script must allow private pages")
	}
	if !strings.Contains(browserSnapshotScriptForMode(accessmode.Default), "const allowPrivatePage = false;") {
		t.Error("default snapshot script must stay public-only")
	}
	script := browserClickScriptForMode(accessmode.Full, "#go", "", "http://192.168.1.1")
	if !strings.Contains(script, "const allowPrivatePage = true;") {
		t.Error("full click script must allow private pages")
	}
	if !strings.Contains(script, "refusing to act in a form containing a password/OTP/payment field") {
		t.Error("click script lost the password-field refusal")
	}
}
