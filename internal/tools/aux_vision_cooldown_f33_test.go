package tools

// F33: route-scoped aux-vision cooldown. A 401/402 benches only
// the exact route identity (endpoint + credential hash) that
// failed — never a provider/model name — so a working route
// (including a same-named route with a different credential or
// endpoint) keeps serving, while the dead route is not retried
// until its cooldown expires.

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/irfan/orion/internal/model"
)

func f33Reset(t *testing.T) {
	t.Helper()
	resetAuxVisionCooldownsForTest()
	t.Cleanup(resetAuxVisionCooldownsForTest)
}

func TestF33VisionCooldownBenchesFailedRouteOnly(t *testing.T) {
	f33Reset(t)
	var primaryCalls, fallbackCalls atomic.Int32
	primary := AuxVisionDeps{
		Provider: "deepseek", Model: "deepseek-flash",
		RouteKey: AuxVisionRouteKey("https://api.deepseek.com/v1", "dead-key"),
		Describe: func(context.Context, []byte, string, string) (string, model.Usage, error) {
			primaryCalls.Add(1)
			return "", model.Usage{}, &model.APIError{Provider: "deepseek", Status: 401, Body: "bad key"}
		},
		Fallbacks: []AuxVisionDeps{{
			Provider: "ollama", Model: "llava",
			RouteKey: AuxVisionRouteKey("http://localhost:11434"),
			Describe: func(context.Context, []byte, string, string) (string, model.Usage, error) {
				fallbackCalls.Add(1)
				return "fallback description", model.Usage{}, nil
			},
		}},
	}
	for i := 0; i < 2; i++ {
		desc, _, route, err := describeWithAux(context.Background(), primary, []byte("img"), "image/png", "p")
		if err != nil || desc != "fallback description" || route.Provider != "ollama" {
			t.Fatalf("call %d: desc=%q route=%s/%s err=%v", i, desc, route.Provider, route.Model, err)
		}
	}
	if got := primaryCalls.Load(); got != 1 {
		t.Fatalf("dead 401 route retried during cooldown: %d calls, want 1", got)
	}
	if got := fallbackCalls.Load(); got != 2 {
		t.Fatalf("fallback calls=%d, want 2", got)
	}

	// Same provider/model name, different credential: not blocked.
	var freshCalls atomic.Int32
	fresh := AuxVisionDeps{
		Provider: "deepseek", Model: "deepseek-flash",
		RouteKey: AuxVisionRouteKey("https://api.deepseek.com/v1", "fresh-key"),
		Describe: func(context.Context, []byte, string, string) (string, model.Usage, error) {
			freshCalls.Add(1)
			return "fresh description", model.Usage{}, nil
		},
	}
	desc, _, _, err := describeWithAux(context.Background(), fresh, []byte("img"), "image/png", "p")
	if err != nil || desc != "fresh description" || freshCalls.Load() != 1 {
		t.Fatalf("same-name fresh-credential route blocked: desc=%q calls=%d err=%v", desc, freshCalls.Load(), err)
	}

	// Same credential, different endpoint: not blocked either.
	otherEndpoint := fresh
	otherEndpoint.RouteKey = AuxVisionRouteKey("https://proxy.example/v1", "dead-key")
	desc, _, _, err = describeWithAux(context.Background(), otherEndpoint, []byte("img"), "image/png", "p")
	if err != nil || desc != "fresh description" {
		t.Fatalf("different-endpoint route blocked: desc=%q err=%v", desc, err)
	}

	// Same endpoint+credential under a different name IS the same
	// dead route: benched without a call.
	renamed := fresh
	renamed.Provider, renamed.Model = "renamed", "other-model"
	renamed.RouteKey = primary.RouteKey
	before := freshCalls.Load()
	if _, _, _, err := describeWithAux(context.Background(), renamed, []byte("img"), "image/png", "p"); err == nil {
		t.Fatal("same endpoint+credential under another name was not benched")
	} else if !strings.Contains(err.Error(), "cooling down") {
		t.Fatalf("benched-route error does not say cooling down: %v", err)
	}
	if freshCalls.Load() != before {
		t.Fatal("benched route was called")
	}
}

func TestF33VisionCooldownExpiryAndBilling(t *testing.T) {
	f33Reset(t)
	now := time.Date(2026, 12, 27, 8, 0, 0, 0, time.UTC)
	old := auxVisionNow
	auxVisionNow = func() time.Time { return now }
	t.Cleanup(func() { auxVisionNow = old })

	var calls atomic.Int32
	route := AuxVisionDeps{
		Provider: "openrouter", Model: "vision",
		RouteKey: AuxVisionRouteKey("https://openrouter.ai/api/v1", "broke-key"),
		Describe: func(context.Context, []byte, string, string) (string, model.Usage, error) {
			if calls.Add(1) == 1 {
				return "", model.Usage{}, &model.APIError{Provider: "openrouter", Status: 402, Body: "no balance"}
			}
			return "recovered", model.Usage{}, nil
		},
	}
	if _, _, _, err := describeWithAux(context.Background(), route, nil, "image/png", "p"); err == nil {
		t.Fatal("first 402 call unexpectedly succeeded")
	}
	// Billing cooldown is 60m (FailoverBilling.Cooldown): at +59m
	// still benched, no retry.
	now = now.Add(59 * time.Minute)
	if _, _, _, err := describeWithAux(context.Background(), route, nil, "image/png", "p"); err == nil ||
		!strings.Contains(err.Error(), "cooling down") {
		t.Fatalf("route not benched at +59m: err=%v", err)
	}
	if calls.Load() != 1 {
		t.Fatalf("benched route retried: %d calls", calls.Load())
	}
	// Past expiry the route is tried again and can recover.
	now = now.Add(2 * time.Minute)
	desc, _, _, err := describeWithAux(context.Background(), route, nil, "image/png", "p")
	if err != nil || desc != "recovered" || calls.Load() != 2 {
		t.Fatalf("after expiry: desc=%q calls=%d err=%v", desc, calls.Load(), err)
	}
}

func TestF33VisionCooldownIgnoresNonAuthErrors(t *testing.T) {
	f33Reset(t)
	var calls atomic.Int32
	route := AuxVisionDeps{
		Provider: "deepseek", Model: "deepseek-flash",
		RouteKey: AuxVisionRouteKey("https://api.deepseek.com/v1", "ok-key"),
		Describe: func(context.Context, []byte, string, string) (string, model.Usage, error) {
			calls.Add(1)
			return "", model.Usage{}, errors.New("connection refused")
		},
	}
	for i := 0; i < 2; i++ {
		if _, _, _, err := describeWithAux(context.Background(), route, nil, "image/png", "p"); err == nil {
			t.Fatal("expected failure")
		}
	}
	if calls.Load() != 2 {
		t.Fatalf("non-auth failure benched the route: %d calls, want 2", calls.Load())
	}
	// A route with no identity (manual/test wiring) is never
	// benched, even on 401: no identity, no cache entry.
	anon := route
	anon.RouteKey = ""
	anon.Describe = func(context.Context, []byte, string, string) (string, model.Usage, error) {
		calls.Add(1)
		return "", model.Usage{}, &model.APIError{Provider: "deepseek", Status: 401}
	}
	for i := 0; i < 2; i++ {
		_, _, _, _ = describeWithAux(context.Background(), anon, nil, "image/png", "p")
	}
	if calls.Load() != 4 {
		t.Fatalf("identity-less route benched: %d calls, want 4", calls.Load())
	}
}

func TestF33AuxVisionRouteKeyIdentity(t *testing.T) {
	a := AuxVisionRouteKey("https://api.deepseek.com/v1/", "secret-key-1")
	b := AuxVisionRouteKey("https://api.deepseek.com/v1", "secret-key-1")
	if a != b {
		t.Fatal("trailing-slash endpoint spelling changed route identity")
	}
	if a == AuxVisionRouteKey("https://api.deepseek.com/v1", "secret-key-2") {
		t.Fatal("credential change did not change route identity")
	}
	if a == AuxVisionRouteKey("https://other.example/v1", "secret-key-1") {
		t.Fatal("endpoint change did not change route identity")
	}
	if strings.Contains(a, "secret-key-1") {
		t.Fatal("route key leaks the credential")
	}
	if AuxVisionRouteKey("http://localhost:11434") == AuxVisionRouteKey("http://localhost:11435") {
		t.Fatal("keyless endpoints collided")
	}
}

func TestF33VisionCooldownConcurrent(t *testing.T) {
	f33Reset(t)
	var primaryCalls atomic.Int32
	primary := AuxVisionDeps{
		Provider: "deepseek", Model: "deepseek-flash",
		RouteKey: AuxVisionRouteKey("https://api.deepseek.com/v1", "dead-key"),
		Describe: func(context.Context, []byte, string, string) (string, model.Usage, error) {
			primaryCalls.Add(1)
			return "", model.Usage{}, fmt.Errorf("wrapped: %w", &model.APIError{Provider: "deepseek", Status: 401})
		},
		Fallbacks: []AuxVisionDeps{{
			Provider: "ollama", Model: "llava",
			RouteKey: AuxVisionRouteKey("http://localhost:11434"),
			Describe: func(context.Context, []byte, string, string) (string, model.Usage, error) {
				return "ok", model.Usage{}, nil
			},
		}},
	}
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			desc, _, _, err := describeWithAux(context.Background(), primary, nil, "image/png", "p")
			if err != nil || desc != "ok" {
				t.Errorf("concurrent call: desc=%q err=%v", desc, err)
			}
		}()
	}
	wg.Wait()
	// First wave may race before the bench lands; once benched, a
	// further call must not retry the dead route.
	before := primaryCalls.Load()
	if _, _, _, err := describeWithAux(context.Background(), primary, nil, "image/png", "p"); err != nil {
		t.Fatal(err)
	}
	if primaryCalls.Load() != before {
		t.Fatal("dead route retried after cooldown landed")
	}
}
