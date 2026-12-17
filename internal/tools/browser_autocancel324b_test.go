package tools

// r324b: the auto ladder must stop when the PARENT ctx is cancelled —
// no session navigate (lease/tab/Firefox auto-launch) and no real-browser
// launch after cancellation. An internal leg timeout with a live parent
// is the designed fallback trigger and must still fall through.

import (
	"context"
	"errors"
	"fmt"
	"net"
	"path/filepath"
	"strings"
	"testing"

	"github.com/irfan/orion/internal/accessmode"
)

func TestBrowserAutoPreCancelledTriesNothing(t *testing.T) {
	bt, err := newBrowserTool(BrowserDeps{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	launched := false
	bt.launchURL = func(ctx context.Context, rawURL string) (string, error) {
		launched = true
		return "must not launch", nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err = bt.ExecuteResult(ctx, autoBrowserCall(t))
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want wrapping context.Canceled", err)
	}
	if launched {
		t.Fatal("launchURL called on a pre-cancelled ctx")
	}
	if !strings.Contains(err.Error(), "no further mode") {
		t.Errorf("err = %v, want it to say no further mode was tried", err)
	}
}

func TestBrowserAutoCancelDuringExtractStopsLadder(t *testing.T) {
	swapResolver(t, publicResolver())
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CACHE_HOME", filepath.Join(home, "cache"))
	bt, err := newBrowserTool(BrowserDeps{Enabled: true, Binary: "sh", SessionEnabled: true}, nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	bt.start = func(ctx context.Context, binary, profileDir string, noSandbox bool) (*browserProcess, error) {
		cancel() // turn cancelled while headless extract was running
		return nil, fmt.Errorf("start aborted: %w", context.Canceled)
	}
	launched := false
	bt.launchURL = func(ctx context.Context, rawURL string) (string, error) {
		launched = true
		return "must not launch", nil
	}
	_, err = bt.ExecuteResult(ctx, autoBrowserCall(t))
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want wrapping context.Canceled", err)
	}
	if launched {
		t.Fatal("launchURL called after cancellation during extract")
	}
	bt.leaseMu.Lock()
	held := bt.leaseHeld
	bt.leaseMu.Unlock()
	if held {
		t.Fatal("session lease acquired after cancellation (session leg ran)")
	}
}

func TestBrowserAutoCancelDuringSessionStopsLaunch(t *testing.T) {
	swapResolver(t, publicResolver())
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close() // nothing listening: dial refused -> auto-launch seam
	bt, err := newBrowserTool(BrowserDeps{
		SessionEnabled: true, BiDiPort: port, AccessMode: accessmode.Full,
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	bt.firefoxRunning = func() bool { return false }
	bt.launchFirefox = func(ctx context.Context, port int) error {
		cancel() // turn cancelled while the session leg was launching
		return fmt.Errorf("launch aborted: %w", context.Canceled)
	}
	launched := false
	bt.launchURL = func(ctx context.Context, rawURL string) (string, error) {
		launched = true
		return "must not launch", nil
	}
	_, err = bt.ExecuteResult(ctx, autoBrowserCall(t))
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want wrapping context.Canceled", err)
	}
	if launched {
		t.Fatal("launchURL called after cancellation during session leg")
	}
}

// The extract leg's OWN timeout (parent still live) is the designed
// fallback trigger: the ladder must still reach the launch leg.
func TestBrowserAutoInternalTimeoutStillFallsThrough(t *testing.T) {
	swapResolver(t, publicResolver())
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CACHE_HOME", filepath.Join(home, "cache"))
	bt, err := newBrowserTool(BrowserDeps{Enabled: true, Binary: "sh"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	bt.start = func(ctx context.Context, binary, profileDir string, noSandbox bool) (*browserProcess, error) {
		return nil, fmt.Errorf("headless leg timed out: %w", context.DeadlineExceeded)
	}
	launched := false
	bt.launchURL = func(ctx context.Context, rawURL string) (string, error) {
		launched = true
		return "launched via test chain", nil
	}
	res, err := bt.ExecuteResult(context.Background(), autoBrowserCall(t))
	if err != nil {
		t.Fatalf("auto: %v", err)
	}
	if !launched {
		t.Fatal("internal extract timeout must still fall through to launch")
	}
	if !strings.Contains(res.Text, "handed the URL to the real-browser launch chain") {
		t.Errorf("result = %q, want launch-chain report", res.Text)
	}
}
