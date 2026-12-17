package tools

// r347 lane B: snapshot download evidence (bididownload330
// residual). Snapshot is the sole read-only session action; it
// must best-effort subscribe browsingContext.downloadWillBegin
// and drain sanitized evidence, without importing intercept
// teardown or failing on an older Firefox.

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func TestBrowserSnapDownload347bSnapshotSubscribes(t *testing.T) {
	f := newFakeBiDi(t)
	tool := sessionTool(f.port(t))
	out, err := tool.Execute(context.Background(),
		json.RawMessage(`{"action":"snapshot","wait_ms":0}`))
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	if strings.Contains(out, "Download:") {
		t.Fatalf("innocent snapshot must carry no download evidence: %q", out)
	}
	// Subscribe + unsubscribe both carry the event (recorded
	// before the call, teardown unsubscribes exactly).
	if n := strings.Count(f.allParams(), bidiDownloadEvent347b); n < 2 {
		t.Fatalf("downloadWillBegin in params x%d, want subscribe+unsubscribe: %s", n, f.allParams())
	}
	if strings.Contains(f.joined(), "network.addIntercept") {
		t.Fatalf("snapshot must not add network intercept: %q", f.joined())
	}
}

func TestBrowserSnapDownload347bEvidenceSanitized(t *testing.T) {
	ev := browserDownloadEvidence347b(json.RawMessage(
		`{"url":"https://example.com/dl?token=SECRET","suggestedFilename":"report\"x\n.pdf"}`))
	if !strings.Contains(ev, "Download:") || !strings.Contains(ev, "did not cancel") ||
		!strings.Contains(ev, "https://example.com/dl") {
		t.Fatalf("evidence = %q", ev)
	}
	for _, leak := range []string{"SECRET", "token", "\n", `"`} {
		// The %q filename quoting adds its own quotes; the raw
		// embedded quote must be gone, checked via report'x.
		if leak == `"` {
			if !strings.Contains(ev, "report'x") {
				t.Fatalf("embedded quote not neutralised: %q", ev)
			}
			continue
		}
		if strings.Contains(ev, leak) {
			t.Fatalf("evidence leaked %q: %q", leak, ev)
		}
	}
	// Malformed params still evidence, never a poison verdict:
	// client is nil, any poison/cancel attempt would panic.
	conn := &bidiConn{contextID: "ctx-1"}
	conn.handleBiDiEvent(bidiDownloadEvent347b, json.RawMessage(`{bad`))
	if len(conn.dialogs319) != 1 || !strings.Contains(conn.dialogs319[0], "Download:") {
		t.Fatalf("malformed evidence = %v", conn.dialogs319)
	}
}

func TestBrowserSnapDownload347bSubscribeBestEffort(t *testing.T) {
	conn := &bidiConn{subscribedEvents: []string{"browsingContext.userPromptOpened"}}
	recordedBeforeCall := false
	subscribeSnapDownload347b(context.Background(), conn,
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
	subscribeSnapDownload347b(context.Background(), conn2,
		func(context.Context, string, map[string]any) error { return errors.New("unknown event") })
	if len(conn2.dialogs319) != 1 || !strings.Contains(conn2.dialogs319[0], "unavailable") {
		t.Fatalf("failure evidence = %v", conn2.dialogs319)
	}
}
