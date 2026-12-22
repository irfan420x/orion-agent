package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"
)

// r851 P0 browser session (re-audit finding 3): teardown
// neutralise must blank the contexts actually blocked by a
// leaked intercept (blockedCtx / unprovenCtx546), not pass on
// another tab's state. Removal hang + blocked child popup:
// child blanked, owner chosen tab NOT blanked.
func TestBrowsess851RemovalHangBlanksBlockedChildNotOwner(t *testing.T) {
	old := teardownLegTimeout337b
	teardownLegTimeout337b = 100 * time.Millisecond
	defer func() { teardownLegTimeout337b = old }()
	f := newFakeBiDi(t)
	f.hangOn = "network.removeIntercept"
	ws, err := dialCDPWebSocket(context.Background(),
		fmt.Sprintf("ws://127.0.0.1:%d/session", f.port(t)))
	if err != nil {
		t.Fatal(err)
	}
	client := newCDPClient(ws, func(string, json.RawMessage, string) {})
	conn := &bidiConn{
		client: client, contextID: "ctx-owner", interceptID: "int-1",
		subscribed: true, subscribedEvents: []string{"network.beforeRequestSent"},
		blockedCtx:     map[string]bool{"ctx-child": true},
		unprovenCtx546: map[string]bool{"ctx-child": true},
	}
	conn.close()
	params := f.allParams()
	if !strings.Contains(params, `"context":"ctx-child"`) ||
		!strings.Contains(params, "about:blank") {
		t.Fatalf("blocked child not blanked; calls=%q params=%q", f.joined(), params)
	}
	if strings.Contains(params, `"context":"ctx-owner"`) {
		t.Fatalf("owner tab blanked for child block (wrong-tab); params=%q", params)
	}
	if !strings.Contains(f.joined(), "session.unsubscribe") {
		t.Fatalf("unsubscribe starved; calls=%q", f.joined())
	}
}

// Pure-core target set: union of unproven + blocked; unknown
// mark adds chosen fail-closed; public-only + no blocked /
// unproven blanks nothing (r546 preserved); empty + not
// public-only blanks chosen.
func TestBrowsess851NeutraliseTargetsUnion(t *testing.T) {
	set := func(ids []string) map[string]bool {
		m := map[string]bool{}
		for _, id := range ids {
			m[id] = true
		}
		return m
	}
	cases := []struct {
		name          string
		unproven      map[string]bool
		blocked       map[string]bool
		publicOnly    bool
		removalFailed bool
		want          map[string]bool
	}{
		{"blocked only removal failed", nil, map[string]bool{"child": true}, false, true, map[string]bool{"child": true}},
		{"union", map[string]bool{"a": true}, map[string]bool{"b": true}, false, true, map[string]bool{"a": true, "b": true}},
		{"unknown plus blocked", map[string]bool{"": true}, map[string]bool{"child": true}, false, true, map[string]bool{"owner": true, "child": true}},
		{"public only", nil, map[string]bool{"owner": true}, true, false, map[string]bool{}},
		{"empty fail closed", nil, nil, false, false, map[string]bool{"owner": true}},
	}
	for _, tc := range cases {
		got := set(neutraliseTargets851("owner", tc.unproven, tc.blocked, tc.publicOnly, tc.removalFailed))
		if len(got) != len(tc.want) {
			t.Errorf("%s: got %v want %v", tc.name, got, tc.want)
			continue
		}
		for id := range tc.want {
			if !got[id] {
				t.Errorf("%s: got %v want %v", tc.name, got, tc.want)
			}
		}
	}
}
