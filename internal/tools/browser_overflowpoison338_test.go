package tools

import (
	"bufio"
	"encoding/json"
	"io"
	"net"
	"testing"
	"time"
)

// r338 lane A: every blocked-event method the overflow verdicts
// can answer must poison the client when its overflow verdict is
// NOT handled (malformed params, dead conn, write timeout).
// Before: network.authRequired, Page.javascriptDialogOpening and
// browsingContext.userPromptOpened were missing from the poison
// set, so an unhandled overflow dropped the blocked event unseen,
// quiesceEvents reported clean, and teardown removed interception
// — releasing a blocked auth request unguarded on a reused BiDi
// session and skipping fail-closed neutralise.
func TestOverflowPoison338Predicate(t *testing.T) {
	for _, method := range []string{
		"Fetch.requestPaused",
		"network.beforeRequestSent",
		"Fetch.authRequired",
		"Target.attachedToTarget",
		"network.authRequired",
		"Page.javascriptDialogOpening",
		"browsingContext.userPromptOpened",
	} {
		if !overflowPoisons338(method) {
			t.Errorf("overflowPoisons338(%q) = false, want true (blocked event)", method)
		}
	}
	for _, method := range []string{
		"",
		"Page.loadEventFired",
		"network.responseCompleted",
		"Runtime.consoleAPICalled",
		"Target.detachedFromTarget",
	} {
		if overflowPoisons338(method) {
			t.Errorf("overflowPoisons338(%q) = true, want false (non-blocked event)", method)
		}
	}
}

// cappedClient338 returns a client whose handler capacity is
// exhausted by blocking handlers, plus the release func.
func cappedClient338(t *testing.T, onOverflow func(string, json.RawMessage) (string, any, bool)) (*cdpClient, func()) {
	t.Helper()
	release := make(chan struct{})
	c := &cdpClient{pending: map[int]chan cdpReply{}, done: make(chan struct{})}
	c.onEvent = func(string, json.RawMessage, string) { <-release }
	c.onOverflow = onOverflow
	for i := 0; i < maxInflightEvents; i++ {
		c.dispatchEvent("Page.loadEventFired", nil)
	}
	return c, func() { close(release) }
}

func TestOverflowPoison338DispatchUnhandled(t *testing.T) {
	cases := []struct {
		name       string
		onOverflow func(string, json.RawMessage) (string, any, bool)
		method     string
		params     json.RawMessage
	}{
		// Malformed params: overflowVerdict returns ok=false.
		{"bidi auth malformed", overflowVerdict, "network.authRequired", json.RawMessage(`{bad`)},
		// Verdict exists but sendOnly fails (no ws / dead conn).
		{"cdp dialog undeliverable", overflowVerdict, "Page.javascriptDialogOpening", json.RawMessage(`{"type":"alert"}`)},
		// No context anywhere: overflowVerdict326b ok=false.
		{"bidi prompt no context", (&bidiConn{}).overflowVerdict326b, "browsingContext.userPromptOpened", json.RawMessage(`{bad`)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c, release := cappedClient338(t, tc.onOverflow)
			c.dispatchEvent(tc.method, tc.params)
			if !c.isPoisoned() {
				t.Fatalf("unhandled overflow %s did not poison client", tc.method)
			}
			release()
			if c.quiesceEvents(2 * time.Second) {
				t.Fatalf("quiesce reported clean after unhandled overflow %s", tc.method)
			}
		})
	}
}

func TestOverflowPoison338InnocentPathsUnchanged(t *testing.T) {
	// Non-blocked overflow event, unhandled: no poison, clean
	// quiesce — exactly as before.
	c, release := cappedClient338(t, overflowVerdict)
	c.dispatchEvent("Page.loadEventFired", nil)
	if c.isPoisoned() {
		t.Fatal("non-blocked overflow event poisoned client")
	}
	release()
	if !c.quiesceEvents(2 * time.Second) {
		t.Fatal("quiesce not clean after non-blocked overflow")
	}

	// Blocked dialog overflow whose verdict IS delivered
	// (sendOnly write lands on a live pipe): no poison.
	clientEnd, serverEnd := net.Pipe()
	defer serverEnd.Close()
	go io.Copy(io.Discard, serverEnd)
	c2, release2 := cappedClient338(t, overflowVerdict)
	c2.ws = &wsConn{conn: clientEnd, br: bufio.NewReader(clientEnd)}
	c2.dispatchEvent("Page.javascriptDialogOpening", json.RawMessage(`{"type":"alert"}`))
	if c2.isPoisoned() {
		t.Fatal("handled overflow dialog verdict poisoned client")
	}
	release2()
	if !c2.quiesceEvents(2 * time.Second) {
		t.Fatal("quiesce not clean after handled overflow verdict")
	}
}
