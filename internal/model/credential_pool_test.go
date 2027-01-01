package model

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// M-C3 (P2-4): credential pool / rotation. A provider may carry
// several API keys (ProviderConfig.APIKey first, then APIKeys in
// order); an auth (401/403) or rate-limit (429) rejection retries
// the same request with the next key instead of failing the turn.
// All keys here are obviously fake.

const (
	fakeKeyOne   = "fake-key-one-not-real"
	fakeKeyTwo   = "fake-key-two-not-real"
	fakeKeyThree = "fake-key-three-not-real"
)

const okChatBody = `{"choices":[{"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":3,"completion_tokens":1,"total_tokens":4}}`

// authRecorder is a fake OpenAI-compatible endpoint that records
// the Authorization header of every request in order and answers
// per the handler's status decision for that header.
type authRecorder struct {
	mu   sync.Mutex
	seen []string
}

func (r *authRecorder) record(h string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.seen = append(r.seen, h)
}

func (r *authRecorder) snapshot() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.seen...)
}

func (r *authRecorder) reset() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.seen = nil
}

// rotationServer serves /v1/chat/completions; decide maps the
// Authorization header to the HTTP status to return. A 200 gets a
// canned completion; anything else a small error body.
func rotationServer(t *testing.T, rec *authRecorder, decide func(auth string) int) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth := r.Header.Get("Authorization")
		rec.record(auth)
		status := decide(auth)
		if status == http.StatusTooManyRequests {
			// A long Retry-After: rotation to the next key must
			// not wait it out (the other key is not throttled),
			// and the single-key path must honour 0 in its own
			// test below by overriding this header there.
			w.Header().Set("Retry-After", "30")
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		if status == http.StatusOK {
			fmt.Fprint(w, okChatBody)
		} else {
			fmt.Fprintf(w, `{"error":{"message":"fake status %d"}}`, status)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func bearer(key string) string { return "Bearer " + key }

func TestCredentialRotation401ThenSuccess(t *testing.T) {
	rec := &authRecorder{}
	srv := rotationServer(t, rec, func(auth string) int {
		if auth == bearer(fakeKeyTwo) {
			return http.StatusOK
		}
		return http.StatusUnauthorized
	})
	p, err := NewProvider(ProviderConfig{
		Name: "deepseek", APIKey: fakeKeyOne, APIKeys: []string{fakeKeyTwo},
		BaseURL: srv.URL + "/v1", Model: "test-model",
	})
	if err != nil {
		t.Fatalf("NewProvider: %v", err)
	}
	var logMu sync.Mutex
	var logs []string
	p.(*openAIProvider).pool.logf = func(format string, args ...any) {
		logMu.Lock()
		defer logMu.Unlock()
		logs = append(logs, fmt.Sprintf(format, args...))
	}
	resp, err := p.Chat(context.Background(), sampleRequest())
	if err != nil {
		t.Fatalf("Chat after rotation: %v", err)
	}
	if resp.Message.Content != "ok" {
		t.Fatalf("content = %q, want ok", resp.Message.Content)
	}
	want := []string{bearer(fakeKeyOne), bearer(fakeKeyTwo)}
	if got := rec.snapshot(); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("Authorization order = %v, want %v (key 1 then key 2, one attempt each)", got, want)
	}
	// The rotation log names provider + key indices only, never
	// key material.
	logMu.Lock()
	joined := strings.Join(logs, "\n")
	logMu.Unlock()
	if !strings.Contains(joined, "deepseek") || !strings.Contains(joined, "key 1/2") || !strings.Contains(joined, "key 2/2") {
		t.Errorf("rotation log = %q, want provider and key 1/2 -> key 2/2 indices", joined)
	}
	if strings.Contains(joined, fakeKeyOne) || strings.Contains(joined, fakeKeyTwo) {
		t.Errorf("rotation log leaked key material: %q", joined)
	}
	// Sticky: the next request starts on the key that worked, so
	// a revoked first key is not paid for on every turn.
	rec.reset()
	if _, err := p.Chat(context.Background(), sampleRequest()); err != nil {
		t.Fatalf("second Chat: %v", err)
	}
	if got := rec.snapshot(); len(got) != 1 || got[0] != bearer(fakeKeyTwo) {
		t.Fatalf("second Chat Authorization = %v, want only key 2 (sticky)", got)
	}
}

func TestCredentialRotation429(t *testing.T) {
	rec := &authRecorder{}
	srv := rotationServer(t, rec, func(auth string) int {
		if auth == bearer(fakeKeyTwo) {
			return http.StatusOK
		}
		return http.StatusTooManyRequests
	})
	p, err := NewProvider(ProviderConfig{
		Name: "custom", APIKeys: []string{fakeKeyOne, fakeKeyTwo},
		BaseURL: srv.URL + "/v1", Model: "test-model",
	})
	if err != nil {
		t.Fatalf("NewProvider: %v", err)
	}
	start := time.Now()
	resp, err := p.Chat(context.Background(), sampleRequest())
	if err != nil {
		t.Fatalf("Chat after 429 rotation: %v", err)
	}
	if resp.Message.Content != "ok" {
		t.Fatalf("content = %q, want ok", resp.Message.Content)
	}
	// The fake sends Retry-After: 30 on the 429. Rotation must
	// not wait it out on the throttled key.
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Fatalf("429 rotation took %v; it must rotate immediately, not honour the throttled key's Retry-After", elapsed)
	}
	want := []string{bearer(fakeKeyOne), bearer(fakeKeyTwo)}
	if got := rec.snapshot(); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("Authorization order = %v, want %v (one attempt per key)", got, want)
	}
}

func TestCredentialRotation403Anthropic(t *testing.T) {
	var mu sync.Mutex
	var seen []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := r.Header.Get("x-api-key")
		mu.Lock()
		seen = append(seen, key)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if key != fakeKeyTwo {
			w.WriteHeader(http.StatusForbidden)
			fmt.Fprint(w, `{"type":"error","error":{"type":"authentication_error","message":"fake forbidden"}}`)
			return
		}
		fmt.Fprint(w, `{"content":[{"type":"text","text":"ok"}],"stop_reason":"end_turn","usage":{"input_tokens":3,"output_tokens":1}}`)
	}))
	defer srv.Close()
	p, err := NewProvider(ProviderConfig{
		Name: "anthropic", APIKeys: []string{fakeKeyOne, fakeKeyTwo},
		BaseURL: srv.URL + "/v1", Model: "test-model",
	})
	if err != nil {
		t.Fatalf("NewProvider: %v", err)
	}
	resp, err := p.Chat(context.Background(), sampleRequest())
	if err != nil {
		t.Fatalf("Chat after 403 rotation: %v", err)
	}
	if resp.Message.Content != "ok" {
		t.Fatalf("content = %q, want ok", resp.Message.Content)
	}
	mu.Lock()
	defer mu.Unlock()
	if fmt.Sprint(seen) != fmt.Sprint([]string{fakeKeyOne, fakeKeyTwo}) {
		t.Fatalf("x-api-key order = %v, want [key1 key2]", seen)
	}
}

func TestCredentialRotationAllKeysFail(t *testing.T) {
	rec := &authRecorder{}
	srv := rotationServer(t, rec, func(string) int { return http.StatusUnauthorized })
	p, err := NewProvider(ProviderConfig{
		Name: "deepseek", APIKeys: []string{fakeKeyOne, fakeKeyTwo, fakeKeyThree},
		BaseURL: srv.URL + "/v1", Model: "test-model",
	})
	if err != nil {
		t.Fatalf("NewProvider: %v", err)
	}
	_, err = p.Chat(context.Background(), sampleRequest())
	if err == nil {
		t.Fatal("Chat with all keys rejected: err = nil, want the 401 to surface")
	}
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.Status != http.StatusUnauthorized {
		t.Fatalf("err = %v, want *APIError status 401 (provider failover classifies it unchanged)", err)
	}
	if class := ClassifyProviderError(err); class != FailoverAuth {
		t.Fatalf("ClassifyProviderError = %v, want auth", class)
	}
	for _, k := range []string{fakeKeyOne, fakeKeyTwo, fakeKeyThree} {
		if strings.Contains(err.Error(), k) {
			t.Fatalf("error leaked key material: %v", err)
		}
	}
	want := []string{bearer(fakeKeyOne), bearer(fakeKeyTwo), bearer(fakeKeyThree)}
	if got := rec.snapshot(); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("Authorization order = %v, want %v (each key exactly once, bounded)", got, want)
	}
}

func TestCredentialRotationNonRotatingErrors(t *testing.T) {
	// 400/404 are not credential failures: another key would get
	// the same answer, so key 2 must not be consumed. 402 DOES
	// rotate (billing is per-key; Irfan 2027-01-01) — covered by
	// TestBillingRotatesCredential + the case below.
	// 5xx keeps the existing same-key retry (maxAttempts) and
	// likewise never rotates.
	cases := []struct {
		status   int
		wantReqs int
	}{
		{http.StatusBadRequest, 1},
		{http.StatusPaymentRequired, 2},
		{http.StatusNotFound, 1},
		{http.StatusInternalServerError, maxAttempts},
	}
	for _, tc := range cases {
		t.Run(fmt.Sprintf("status_%d", tc.status), func(t *testing.T) {
			rec := &authRecorder{}
			srv := rotationServer(t, rec, func(string) int { return tc.status })
			p, err := NewProvider(ProviderConfig{
				Name: "deepseek", APIKeys: []string{fakeKeyOne, fakeKeyTwo},
				BaseURL: srv.URL + "/v1", Model: "test-model",
			})
			if err != nil {
				t.Fatalf("NewProvider: %v", err)
			}
			if _, err := p.Chat(context.Background(), sampleRequest()); err == nil {
				t.Fatalf("Chat status %d: err = nil, want error", tc.status)
			}
			got := rec.snapshot()
			if len(got) != tc.wantReqs {
				t.Fatalf("status %d: %d requests %v, want %d", tc.status, len(got), got, tc.wantReqs)
			}
			if tc.status != http.StatusPaymentRequired {
				for _, auth := range got {
					if auth != bearer(fakeKeyOne) {
						t.Fatalf("status %d consumed key 2 (%v); non-rotating errors must not rotate", tc.status, got)
					}
				}
			}
		})
	}
}

func TestSingleKeyAndKeylessUnchanged(t *testing.T) {
	t.Run("single key 401 fails at once", func(t *testing.T) {
		rec := &authRecorder{}
		srv := rotationServer(t, rec, func(string) int { return http.StatusUnauthorized })
		p, err := NewProvider(ProviderConfig{
			Name: "deepseek", APIKey: fakeKeyOne,
			BaseURL: srv.URL + "/v1", Model: "test-model",
		})
		if err != nil {
			t.Fatalf("NewProvider: %v", err)
		}
		if _, err := p.Chat(context.Background(), sampleRequest()); err == nil {
			t.Fatal("Chat: err = nil, want 401")
		}
		if got := rec.snapshot(); len(got) != 1 || got[0] != bearer(fakeKeyOne) {
			t.Fatalf("requests = %v, want exactly one with the single key", got)
		}
	})
	t.Run("single key 429 keeps same-key retry", func(t *testing.T) {
		rec := &authRecorder{}
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			rec.record(r.Header.Get("Authorization"))
			w.Header().Set("Retry-After", "0")
			w.WriteHeader(http.StatusTooManyRequests)
			fmt.Fprint(w, `{"error":{"message":"fake throttled"}}`)
		}))
		defer srv.Close()
		p, err := NewProvider(ProviderConfig{
			Name: "deepseek", APIKey: fakeKeyOne,
			BaseURL: srv.URL + "/v1", Model: "test-model",
		})
		if err != nil {
			t.Fatalf("NewProvider: %v", err)
		}
		_, err = p.Chat(context.Background(), sampleRequest())
		var apiErr *APIError
		if !errors.As(err, &apiErr) || apiErr.Status != http.StatusTooManyRequests {
			t.Fatalf("err = %v, want *APIError 429", err)
		}
		got := rec.snapshot()
		if len(got) != maxAttempts {
			t.Fatalf("single-key 429 made %d requests, want %d (existing retry unchanged)", len(got), maxAttempts)
		}
		for _, auth := range got {
			if auth != bearer(fakeKeyOne) {
				t.Fatalf("single-key 429 sent %v, want only the one key", got)
			}
		}
	})
	t.Run("keyless custom sends no Authorization and does not rotate", func(t *testing.T) {
		rec := &authRecorder{}
		srv := rotationServer(t, rec, func(string) int { return http.StatusUnauthorized })
		p, err := NewProvider(ProviderConfig{
			Name: "custom", BaseURL: srv.URL + "/v1", Model: "test-model",
		})
		if err != nil {
			t.Fatalf("NewProvider: %v", err)
		}
		if _, err := p.Chat(context.Background(), sampleRequest()); err == nil {
			t.Fatal("Chat: err = nil, want 401")
		}
		if got := rec.snapshot(); len(got) != 1 || got[0] != "" {
			t.Fatalf("keyless requests = %q, want exactly one with no Authorization header", got)
		}
	})
}

func TestCredentialRotationStream(t *testing.T) {
	rec := &authRecorder{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth := r.Header.Get("Authorization")
		rec.record(auth)
		if auth != bearer(fakeKeyTwo) {
			w.WriteHeader(http.StatusUnauthorized)
			fmt.Fprint(w, `{"error":{"message":"fake unauthorized"}}`)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"ok\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
	}))
	defer srv.Close()
	p, err := NewProvider(ProviderConfig{
		Name: "deepseek", APIKeys: []string{fakeKeyOne, fakeKeyTwo},
		BaseURL: srv.URL + "/v1", Model: "test-model",
	})
	if err != nil {
		t.Fatalf("NewProvider: %v", err)
	}
	var chunks []string
	resp, err := p.Stream(context.Background(), sampleRequest(), func(chunk string) error {
		chunks = append(chunks, chunk)
		return nil
	})
	if err != nil {
		t.Fatalf("Stream after rotation: %v", err)
	}
	if resp.Message.Content != "ok" || strings.Join(chunks, "") != "ok" {
		t.Fatalf("stream content = %q chunks %q, want ok", resp.Message.Content, chunks)
	}
	want := []string{bearer(fakeKeyOne), bearer(fakeKeyTwo)}
	if got := rec.snapshot(); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("stream Authorization order = %v, want %v", got, want)
	}
}

func TestCredentialPoolConcurrentRotation(t *testing.T) {
	rec := &authRecorder{}
	srv := rotationServer(t, rec, func(auth string) int {
		if auth == bearer(fakeKeyTwo) {
			return http.StatusOK
		}
		return http.StatusUnauthorized
	})
	p, err := NewProvider(ProviderConfig{
		Name: "deepseek", APIKeys: []string{fakeKeyOne, fakeKeyTwo},
		BaseURL: srv.URL + "/v1", Model: "test-model",
	})
	if err != nil {
		t.Fatalf("NewProvider: %v", err)
	}
	const workers = 16
	var wg sync.WaitGroup
	errs := make(chan error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			resp, err := p.Chat(context.Background(), sampleRequest())
			if err == nil && resp.Message.Content != "ok" {
				err = fmt.Errorf("content %q, want ok", resp.Message.Content)
			}
			errs <- err
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("concurrent Chat: %v", err)
		}
	}
}

func TestProviderConfigKeysNormalization(t *testing.T) {
	cfg := ProviderConfig{
		APIKey:  " " + fakeKeyOne + " ",
		APIKeys: []string{"", fakeKeyTwo, fakeKeyOne, "  ", fakeKeyThree},
	}
	want := []string{fakeKeyOne, fakeKeyTwo, fakeKeyThree}
	if got := cfg.Keys(); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("Keys() = %v, want %v (api_key first, trimmed, empties dropped, duplicates removed)", got, want)
	}
	if got := (ProviderConfig{}).Keys(); len(got) != 0 {
		t.Fatalf("keyless Keys() = %v, want empty", got)
	}
	// A key-requiring provider accepts a pool with no api_key.
	if _, err := NewProvider(ProviderConfig{
		Name: "deepseek", APIKeys: []string{fakeKeyOne}, Model: "test-model",
	}); err != nil {
		t.Fatalf("NewProvider with only api_keys: %v", err)
	}
	if _, err := NewProvider(ProviderConfig{Name: "deepseek", Model: "test-model"}); err == nil {
		t.Fatal("NewProvider deepseek with no key at all: err = nil, want key-required error")
	}
}
