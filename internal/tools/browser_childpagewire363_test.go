package tools

import (
	"os"
	"strings"
	"testing"
)

// r363: whole-file browser.go promotions keep dropping legs
// (finalurl893b1fbe dropped this one). Pin that
// handleAttachedTarget actually calls the fail-closed
// enableChildPage345 helper and that the discarded-result
// best-effort Page.enable form (resume anyway on refusal)
// is absent — helper with zero callers = dropped leg.
func TestBrowserChildPageWire363WiringPin(t *testing.T) {
	src, err := os.ReadFile("browser.go")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(src), "if !enableChildPage345(ctx,") {
		t.Fatal("handleAttachedTarget does not call enableChildPage345 (fail-closed child Page.enable leg dropped)")
	}
	if strings.Contains(string(src), `_, _ = client.callWithSession(ctx, p.SessionID, "Page.enable"`) {
		t.Fatal("discarded-result child Page.enable form present: refusal would resume the child unguarded")
	}
}
