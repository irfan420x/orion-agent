package tools

import (
	"context"
	"strings"
	"testing"
)

// cdpquery1266: Chromium's webSocketDebuggerUrl never carries a
// query or fragment. A spoofed /json/list reply appending either
// (including a bare trailing '#', which parses to an empty
// Fragment) must be refused by both CDP guards, not forwarded in
// the handshake request URI.
func TestCDPQuery1266DebuggerURLQueryFragmentRefused(t *testing.T) {
	bad := []string{
		"ws://127.0.0.1:9222/devtools/page/1?x=y",
		"ws://127.0.0.1:9222/devtools/page/1?",
		"ws://127.0.0.1:9222/devtools/page/1#",
		"ws://127.0.0.1:9222/devtools/page/1#frag",
	}
	for _, raw := range bad {
		if err := validateDebuggerWSURL(raw, 9222); err == nil {
			t.Errorf("validateDebuggerWSURL(%q) = nil, want refusal", raw)
		}
		if _, err := dialCDPWebSocket(context.Background(), raw); err == nil ||
			!strings.Contains(err.Error(), "refusing DevTools websocket") {
			t.Errorf("dialCDPWebSocket(%q) = %v, want guard refusal before dial", raw, err)
		}
	}
	// Percent-encoded shapes in the path stay legal, and the plain
	// Chromium shape still validates.
	for _, raw := range []string{
		"ws://127.0.0.1:9222/devtools/page/1",
		"ws://127.0.0.1:9222/devtools/page/a%23b%3Fc",
	} {
		if err := validateDebuggerWSURL(raw, 9222); err != nil {
			t.Errorf("validateDebuggerWSURL(%q) = %v, want nil", raw, err)
		}
	}
}
