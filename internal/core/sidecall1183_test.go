package core

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/irfan/orion/internal/model"
	"github.com/irfan/orion/internal/tools"
)

// r1183: side calls carry no tools; the or-free cascade can route
// them to a toolcall-only model that deterministically 400s on the
// empty tools array (song1181: selector 400 ScaleDown, side=11696).
// That failure will repeat identically every turn, so after the
// first tools-shape 400 the task's side call must be suppressed
// for a cooldown — no provider hit, caller degrades (selector ->
// keyword scoring) — instead of burning the full prompt each turn.
// Transient errors must not trip it, and expiry re-probes once.

var errTools4001183 = errors.New(`memory selector provider call: or-free: request failed with status 400: {"error": {"message": "The toolcall model requires a non-empty 'tools' array; it can only respond with a tool choice", "code": 400, "metadata": {"provider_name": "ScaleDown"}}}`)

func TestSideCallTools400Breaker1183(t *testing.T) {
	manifest := typedMemoryManifest(testTypedMemories())

	t.Run("second selector call does not hit provider", func(t *testing.T) {
		main := &fakeProvider{chatFn: func(int, model.ChatRequest) (*model.ChatResponse, error) {
			return nil, errTools4001183
		}}
		a := newTestAgent(t, testConfig(5), main, tools.NewRegistry(), newFakeStore())
		if _, err := a.defaultMemorySelector(context.Background(), manifest, "hello", nil, nil); err == nil {
			t.Fatal("first call: want error")
		}
		if _, err := a.defaultMemorySelector(context.Background(), manifest, "hello again", nil, nil); err == nil {
			t.Fatal("second call: want suppressed error so caller falls back")
		}
		if main.calls() != 1 {
			t.Fatalf("provider calls = %d, want 1 (second suppressed, no burn)", main.calls())
		}
	})

	t.Run("transient error does not trip", func(t *testing.T) {
		main := &fakeProvider{chatFn: func(int, model.ChatRequest) (*model.ChatResponse, error) {
			return nil, errors.New("or-free: request failed with status 429: rate limited")
		}}
		a := newTestAgent(t, testConfig(5), main, tools.NewRegistry(), newFakeStore())
		for i := 0; i < 2; i++ {
			if _, err := a.defaultMemorySelector(context.Background(), manifest, "hello", nil, nil); err == nil {
				t.Fatal("want error")
			}
		}
		if main.calls() != 2 {
			t.Fatalf("provider calls = %d, want 2 (429 must not suppress)", main.calls())
		}
	})

	t.Run("cooldown expiry re-probes and success clears", func(t *testing.T) {
		fail := true
		main := &fakeProvider{chatFn: func(int, model.ChatRequest) (*model.ChatResponse, error) {
			if fail {
				return nil, errTools4001183
			}
			return sideReply(`["prefer-brevity"]`, 10), nil
		}}
		a := newTestAgent(t, testConfig(5), main, tools.NewRegistry(), newFakeStore())
		a.sideCallBreakerCooldown1183 = time.Millisecond
		if _, err := a.defaultMemorySelector(context.Background(), manifest, "hello", nil, nil); err == nil {
			t.Fatal("first call: want error")
		}
		fail = false
		time.Sleep(5 * time.Millisecond)
		got, err := a.defaultMemorySelector(context.Background(), manifest, "hello", nil, nil)
		if err != nil || len(got) != 1 {
			t.Fatalf("after cooldown: got=%v err=%v, want re-probe success", got, err)
		}
		if main.calls() != 2 {
			t.Fatalf("provider calls = %d, want 2", main.calls())
		}
	})
}
