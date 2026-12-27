// rc13 coordinator regression test: the approval log lines must
// write to the writer captured when the hook was installed, not to
// whatever os.Stderr points at when the hook fires.
//
// CI run 740 (-race, full package) then showed the test itself was
// the race: it swapped the os.Stderr global (pipe A -> B, deferred
// restore) while other messaging goroutines read that global — 6
// data races, sole failing test. The fix injects the log writer
// (approvalPrompterRouted / installApprovalExpiryRouted), so this
// test never touches os.Stderr: it installs with a buffer, lets the
// request expire, and asserts the prompt + expiry lines landed in
// the buffer and the global is untouched.
package messaging

import (
	"bytes"
	"context"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/irfan/orion/internal/permissions"
)

// rc13SyncBuffer is a goroutine-safe bytes.Buffer: the expiry hook and
// its edit goroutine write while the test polls.
type rc13SyncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *rc13SyncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *rc13SyncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func TestRC13ApprovalExpiryLogsToInstallTimeStderr(t *testing.T) {
	stderrBefore := os.Stderr
	logs := &rc13SyncBuffer{}

	fake := newQueueFake()
	srv := httptest.NewServer(fake)
	defer srv.Close()
	gw, err := NewTelegramGateway(testToken, WithBaseURL(srv.URL), WithAllowedChats(77))
	if err != nil {
		t.Fatal(err)
	}
	cards := NewApprovalCards()
	gate := permissions.NewGate(permissions.NewRuleStore(""), approvalPrompterRouted(gw, cards, 0, "test", logs))
	gate.SetTimeout(150 * time.Millisecond)
	installApprovalExpiryRouted(gate, gw, cards, 0, "test", logs)

	ctx := permissions.WithApprovalContext(context.Background(), 77, 77)
	resultCh := make(chan bool, 1)
	go func() {
		ok, _, _ := gate.Check(ctx, "shell_exec", `{"command":"echo hi"}`)
		resultCh <- ok
	}()
	var reqID string
	var cardMsgID int64
	waitFor(t, "approval card for chat 77", func() bool {
		reqID, cardMsgID = approvalCardID(fake, 77)
		return reqID != ""
	})
	select {
	case ok := <-resultCh:
		if ok {
			t.Error("Check returned true for an unanswered request, want false (expired)")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Check did not return after the approval window")
	}
	waitFor(t, "expired card edited in place", func() bool {
		fake.mu.Lock()
		defer fake.mu.Unlock()
		for _, e := range fake.edits {
			if e.MsgID == cardMsgID && strings.Contains(e.Text, "Expired") && e.HasKeys {
				return true
			}
		}
		return false
	})
	waitFor(t, "expiry line in injected writer", func() bool {
		return strings.Contains(logs.String(), "approval expired: request "+reqID)
	})
	if !strings.Contains(logs.String(), "approval prompt:") {
		t.Errorf("injected writer = %q, want it to contain the prompt line", logs.String())
	}
	if os.Stderr != stderrBefore {
		t.Error("os.Stderr global was swapped; the injected-writer path must never touch it")
	}
}
