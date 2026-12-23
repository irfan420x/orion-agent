package core

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// sidestate1267: loadSideBreaker1193 used plain os.ReadFile on
// DataDir/side-breaker.json — a FIFO plant blocked every side
// call forever (under sideRouteMu) and an over-cap file loaded
// whole. Both must fail open promptly, like corrupt state does:
// the provider is called once and the caller gets its response.
func TestSideBreakerStateBounded1267(t *testing.T) {
	t.Run("fifo plant fails open promptly", func(t *testing.T) {
		dir := t.TempDir()
		if err := syscall.Mkfifo(filepath.Join(dir, "side-breaker.json"), 0o600); err != nil {
			t.Fatalf("Mkfifo: %v", err)
		}
		p := emptyProvider1193("or-free", "or-free")
		a := agent1193(t, dir, p)
		done := make(chan error, 1)
		go func() {
			_, err := a.runSideCall(context.Background(), SideTaskSelector, sideReq1187(), nil)
			done <- err
		}()
		select {
		case err := <-done:
			if err != nil {
				t.Fatalf("fifo state: want fail-open response, got %v", err)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("fifo state: side call blocked >5s, want prompt fail-open")
		}
		if p.calls() != 1 {
			t.Fatalf("provider calls = %d, want 1", p.calls())
		}
	})

	t.Run("over-cap valid state fails open", func(t *testing.T) {
		dir := t.TempDir()
		// Valid suppression entry for the current route, padded
		// past any sane cap via an ignored field: pre-fix this
		// loads whole and suppresses (0 provider calls).
		until := time.Now().Add(time.Hour).UTC().Format(time.RFC3339Nano)
		state := `{"entries":{"selector":{"until":"` + until +
			`","route":"or-free\u0000or-free"}},"pad":"` +
			strings.Repeat("x", 1<<20) + `"}`
		if err := os.WriteFile(filepath.Join(dir, "side-breaker.json"), []byte(state), 0o600); err != nil {
			t.Fatal(err)
		}
		p := emptyProvider1193("or-free", "or-free")
		a := agent1193(t, dir, p)
		if _, err := a.runSideCall(context.Background(), SideTaskSelector, sideReq1187(), nil); err != nil {
			t.Fatalf("over-cap state: want fail-open response, got %v", err)
		}
		if p.calls() != 1 {
			t.Fatalf("provider calls = %d, want 1 (over-cap state refused, not honoured)", p.calls())
		}
	})
}
