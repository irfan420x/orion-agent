package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

// r387 lane A: teardown blanked the owner's live tab after a
// successful DDG click (Atlas 85230fa0 title FAIL). Two over-broad
// legs: any guard refusal marked the context hostile, and
// neutralise always added the chosen context. Benign refusal must
// fail its request without dooming the tab; proven non-public
// attempt and unknown-context poison stay fail-closed.

func teardown387Conn(t *testing.T) (*fakeSessionServer, *bidiConn) {
	t.Helper()
	f := newFakeBiDi(t)
	ws, err := dialCDPWebSocket(context.Background(),
		fmt.Sprintf("ws://127.0.0.1:%d/session", f.port(t)))
	if err != nil {
		t.Fatal(err)
	}
	conn := &bidiConn{
		contextID:  "ctx-own",
		guard:      newBrowserGuard(nil),
		handlerCtx: context.Background(),
	}
	conn.client = newCDPClient(ws, func(string, json.RawMessage, string) {})
	return f, conn
}

func teardown387Event(conn *bidiConn, url string) {
	conn.handleBiDiEvent("network.beforeRequestSent", json.RawMessage(
		fmt.Sprintf(`{"context":"ctx-own","isBlocked":true,"request":{"request":"req-1","url":%q}}`, url)))
}

// Benign refusal (blocked extension scheme): request failed
// closed, context NOT marked hostile, teardown does not blank.
func TestBrowserTeardown387BenignRefusalNoBlank(t *testing.T) {
	f, conn := teardown387Conn(t)
	teardown387Event(conn, "moz-extension://abc/page.js")
	if len(conn.failedCtx) != 0 {
		t.Fatalf("benign scheme refusal marked hostile: %v", conn.failedCtx)
	}
	conn.interceptID = "int-1"
	conn.subscribed = true
	conn.subscribedEvents = []string{"network.beforeRequestSent"}
	conn.close()
	if strings.Contains(f.joined(), "browsingContext.navigate") {
		t.Fatalf("benign teardown blanked tab; calls=%q params=%q", f.joined(), f.allParams())
	}
	if !strings.Contains(f.joined(), "network.failRequest") {
		t.Fatalf("benign request must still fail closed; calls=%q", f.joined())
	}
}

// Proven non-public attempt by the chosen tab: hostile, blanked
// before removal (fail-closed preserved).
func TestBrowserTeardown387PrivateAttemptBlanksChosen(t *testing.T) {
	f, conn := teardown387Conn(t)
	teardown387Event(conn, "http://127.0.0.1/admin")
	if !conn.failedCtx["ctx-own"] {
		t.Fatalf("private attempt not marked hostile: %v", conn.failedCtx)
	}
	conn.interceptID = "int-1"
	conn.subscribed = true
	conn.subscribedEvents = []string{"network.beforeRequestSent"}
	conn.close()
	if !strings.Contains(f.allParams(), `"context":"ctx-own"`) ||
		!strings.Contains(f.allParams(), "about:blank") {
		t.Fatalf("hostile chosen tab must blank; params=%q", f.allParams())
	}
}

// Hostile context is a different tab: blank exactly that one,
// spare the owner's live tab.
func TestBrowserTeardown387HostileOtherSparesChosen(t *testing.T) {
	f, conn := teardown387Conn(t)
	conn.interceptID = "int-1"
	conn.subscribed = true
	conn.subscribedEvents = []string{"network.beforeRequestSent"}
	conn.failedCtx = map[string]bool{"ctx-other": true}
	conn.close()
	if !strings.Contains(f.allParams(), `"context":"ctx-other"`) {
		t.Fatalf("hostile other context must blank; params=%q", f.allParams())
	}
	if strings.Contains(f.allParams(), `"context":"ctx-own"`) {
		t.Fatalf("owner live tab blanked for other context; params=%q", f.allParams())
	}
}

// Unknown-context poison (no blocked context recorded):
// fail-closed blank of the chosen tab is unchanged.
func TestBrowserTeardown387UnknownPoisonBlanksChosen(t *testing.T) {
	f, conn := teardown387Conn(t)
	conn.interceptID = "int-1"
	conn.subscribed = true
	conn.subscribedEvents = []string{"network.beforeRequestSent"}
	conn.client.poison()
	conn.close()
	if !strings.Contains(f.allParams(), `"context":"ctx-own"`) ||
		!strings.Contains(f.allParams(), "about:blank") {
		t.Fatalf("unknown poison must blank chosen; params=%q", f.allParams())
	}
}
