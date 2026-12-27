package mcp

import (
	"context"
	"errors"
	"io"
	"log"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// F25: a hung server that never reads its stdin must not wedge
// Call past the caller's context deadline. Before the fix,
// writeJSON took writeMu and called stdin.Write with no context
// bound, and Call only selected on ctx after the write returned —
// so a full pipe (server not reading) blocked Write holding
// writeMu forever and the ctx timeout never fired.

// blockingWriteCloser models a pipe to a server that never reads:
// Write blocks until Close, exactly the unblock the fix relies on
// (closing the transport / killing the process makes the real
// pipe write fail).
type blockingWriteCloser struct {
	entered   chan struct{}
	release   chan struct{}
	enterOnce sync.Once
	closeOnce sync.Once
	closed    atomic.Bool
}

func newBlockingWriteCloser() *blockingWriteCloser {
	return &blockingWriteCloser{
		entered: make(chan struct{}),
		release: make(chan struct{}),
	}
}

func (w *blockingWriteCloser) Write(p []byte) (int, error) {
	w.enterOnce.Do(func() { close(w.entered) })
	<-w.release
	return 0, io.ErrClosedPipe
}

func (w *blockingWriteCloser) Close() error {
	w.closeOnce.Do(func() {
		w.closed.Store(true)
		close(w.release)
	})
	return nil
}

func TestCallBlockedWriteTimesOutAndFailsFast(t *testing.T) {
	bw := newBlockingWriteCloser()
	defer func() { _ = bw.Close() }()
	c := NewClient("hung", ServerConfig{}, t.TempDir())
	c.SetLogger(log.New(io.Discard, "", 0))
	c.stdin = bw
	c.mu.Lock()
	c.started = true
	c.mu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	done := make(chan error, 1)
	start := time.Now()
	go func() { done <- c.Call(ctx, "tools/call", map[string]any{}, nil) }()
	select {
	case err := <-done:
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("Call error = %v, want context.DeadlineExceeded", err)
		}
		if elapsed := time.Since(start); elapsed > 2*time.Second {
			t.Fatalf("Call took %v under a 100ms ctx, want prompt bounded return", elapsed)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Call still blocked 3s after a 100ms ctx deadline: write is not ctx-bound")
	}
	if !bw.closed.Load() {
		t.Error("transport was not closed on write deadline; blocked Write would never unblock")
	}
	if c.Alive() {
		t.Error("client still Alive after write deadline, want dead")
	}

	// Subsequent calls fail fast with the death error instead of
	// queueing behind the wedged writeMu.
	done2 := make(chan error, 1)
	start = time.Now()
	go func() { done2 <- c.Call(context.Background(), "tools/call", map[string]any{}, nil) }()
	select {
	case err := <-done2:
		if err == nil {
			t.Fatal("second Call on dead client returned nil error")
		}
		if elapsed := time.Since(start); elapsed > time.Second {
			t.Fatalf("second Call took %v, want fast fail", elapsed)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("second Call blocked on dead client, want fast fail")
	}

	// Notifications to the dead client also fail fast, not block.
	if err := c.notify(context.Background(), "notifications/initialized", map[string]any{}); err == nil {
		t.Error("notify on dead client returned nil error")
	}
}

// A context already cancelled before any byte is written must not
// kill a healthy server: nothing was sent, so there is no
// half-line and no reason to tear the transport down.
type recordingWriteCloser struct {
	mu  sync.Mutex
	buf []byte
}

func (w *recordingWriteCloser) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.buf = append(w.buf, p...)
	return len(p), nil
}

func (w *recordingWriteCloser) Close() error { return nil }

func TestCallPreCancelledContextDoesNotKillServer(t *testing.T) {
	rw := &recordingWriteCloser{}
	c := NewClient("healthy", ServerConfig{}, t.TempDir())
	c.SetLogger(log.New(io.Discard, "", 0))
	c.stdin = rw
	c.mu.Lock()
	c.started = true
	c.mu.Unlock()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := c.Call(ctx, "tools/call", map[string]any{}, nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("Call error = %v, want context.Canceled", err)
	}
	rw.mu.Lock()
	wrote := len(rw.buf)
	rw.mu.Unlock()
	if wrote != 0 {
		t.Errorf("wrote %d bytes for a pre-cancelled call, want 0", wrote)
	}
	if !c.Alive() {
		t.Error("pre-cancelled call killed the server, want still Alive")
	}
}
