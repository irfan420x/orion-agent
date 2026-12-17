package tools

// r353 lane B: intercept-leg download evidence
// (bididownload330 residual). Navigate/click/type/scroll are
// the actions that can trigger a download; they must
// best-effort subscribe browsingContext.downloadWillBegin and
// drain sanitized evidence, without failing on an older
// Firefox or changing the innocent result. Snapshot leg is
// snapdownload347b/snap2f352 (!intercept, mutually exclusive).

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func TestBrowserBidIntercept353bNavigateSubscribes(t *testing.T) {
	f := newFakeBiDi(t)
	tool := sessionTool(f.port(t))
	out, err := tool.Execute(context.Background(),
		json.RawMessage(`{"action":"navigate","url":"https://example.com/","wait_ms":0}`))
	if err != nil {
		t.Fatalf("navigate: %v", err)
	}
	if strings.Contains(out, "Download:") {
		t.Fatalf("innocent navigate must carry no download evidence: %q", out)
	}
	// Subscribe + unsubscribe both carry the event (recorded
	// before the call, teardown unsubscribes exactly).
	if n := strings.Count(f.allParams(), bidiDownloadEvent347b); n < 2 {
		t.Fatalf("downloadWillBegin in params x%d, want subscribe+unsubscribe: %s", n, f.allParams())
	}
	if !strings.Contains(f.joined(), "network.addIntercept") {
		t.Fatalf("navigate must keep addIntercept: %q", f.joined())
	}
}

func TestBrowserBidIntercept353bHandlerEvidenceNoPoison(t *testing.T) {
	// Malformed params still evidence, never a poison verdict:
	// client is nil, any poison/cancel attempt would panic.
	conn := &bidiConn{contextID: "ctx-1", interceptLeg: true}
	conn.handleBiDiEvent(bidiDownloadEvent347b, json.RawMessage(
		`{"url":"https://example.com/dl?token=SECRET","suggestedFilename":"a.pdf"}`))
	if len(conn.dialogs319) != 1 || !strings.Contains(conn.dialogs319[0], "Download:") ||
		!strings.Contains(conn.dialogs319[0], "did not cancel") {
		t.Fatalf("evidence = %v", conn.dialogs319)
	}
	if strings.Contains(conn.dialogs319[0], "SECRET") {
		t.Fatalf("evidence leaked secret: %q", conn.dialogs319[0])
	}
}

func TestBrowserBidIntercept353bSubscribeBestEffort(t *testing.T) {
	conn := &bidiConn{subscribedEvents: []string{"network.beforeRequestSent"}}
	recordedBeforeCall := false
	subscribeInterceptDownload353b(context.Background(), conn,
		func(_ context.Context, method string, params map[string]any) error {
			if method != "session.subscribe" {
				t.Fatalf("method = %q", method)
			}
			for _, ev := range conn.subscribedEvents {
				if ev == bidiDownloadEvent347b {
					recordedBeforeCall = true
				}
			}
			return nil
		})
	if !recordedBeforeCall {
		t.Fatal("event must be recorded before the call (teardown unsubscribe)")
	}
	if len(conn.dialogs319) != 0 {
		t.Fatalf("innocent subscribe must record no evidence: %v", conn.dialogs319)
	}
	conn2 := &bidiConn{}
	subscribeInterceptDownload353b(context.Background(), conn2,
		func(context.Context, string, map[string]any) error { return errors.New("unknown event") })
	if len(conn2.dialogs319) != 1 || !strings.Contains(conn2.dialogs319[0], "unavailable") ||
		!strings.Contains(conn2.dialogs319[0], "this action") {
		t.Fatalf("failure evidence = %v", conn2.dialogs319)
	}
}
