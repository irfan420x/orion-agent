package tools

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

// r649 core: awaiting-owner handoff bound chat+origin+selector,
// one-shot, short TTL, fail-closed; code never in errors/results.
func TestCodeHandoff649Core(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	h, err := beginCodeHandoff649(42, "https://accounts.spotify.com", "#code", now)
	if err != nil {
		t.Fatal(err)
	}
	code, err := h.answer649(42, "https://accounts.spotify.com", " 123 456 ", now.Add(time.Minute))
	if err != nil || code != "123456" {
		t.Fatalf("code=%q err=%v", code, err)
	}
	if _, err := h.answer649(42, "https://accounts.spotify.com", "123456", now.Add(time.Minute)); err == nil {
		t.Fatal("second answer must fail (one-shot)")
	}
	// Binding mismatch, expiry, decline, bad shape: all fail closed,
	// none echo the supplied text.
	for _, tc := range []struct {
		chat   int64
		origin string
		raw    string
		at     time.Time
	}{
		{43, "https://accounts.spotify.com", "123456", now},
		{42, "https://evil.example", "123456", now},
		{42, "https://accounts.spotify.com", "123456", now.Add(codeHandoffTTL649 + time.Second)},
		{42, "https://accounts.spotify.com", "cancel", now},
		{42, "https://accounts.spotify.com", "12", now},
		{42, "https://accounts.spotify.com", "1234567890123", now},
		{42, "https://accounts.spotify.com", "12 34;DROP", now},
	} {
		hh, err := beginCodeHandoff649(42, "https://accounts.spotify.com", "#code", now)
		if err != nil {
			t.Fatal(err)
		}
		got, err := hh.answer649(tc.chat, tc.origin, tc.raw, tc.at)
		if err == nil || got != "" {
			t.Fatalf("answer(%d,%s,%q) = %q,%v want refusal", tc.chat, tc.origin, tc.raw, got, err)
		}
		if strings.Contains(err.Error(), "123456") || strings.Contains(err.Error(), "DROP") {
			t.Fatalf("error echoes code material: %v", err)
		}
	}
	if _, err := beginCodeHandoff649(0, "https://example.com", "#code", now); err == nil {
		t.Fatal("chatless handoff must refuse")
	}
	if _, err := beginCodeHandoff649(42, "about:blank", "#code", now); err == nil {
		t.Fatal("about:blank handoff must refuse")
	}
}

// r649 orchestration: verify origin before ask AND after answer;
// any failure means the code is never typed.
func TestRunCodeHandoff649(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	run := func(ask func() (string, error), verifyErrs []error) (string, string, error) {
		h, _ := beginCodeHandoff649(42, "https://example.com", "#code", now)
		typed := ""
		vi := 0
		tag, err := runCodeHandoff649(context.Background(), h,
			func(context.Context) (string, error) { return ask() },
			func(context.Context) error {
				e := verifyErrs[vi]
				if vi < len(verifyErrs)-1 {
					vi++
				}
				return e
			},
			func(_ context.Context, code string) (string, error) { typed = code; return "input", nil },
			func() time.Time { return now })
		return tag, typed, err
	}
	tag, typed, err := run(func() (string, error) { return "654321", nil }, []error{nil, nil})
	if err != nil || tag != "input" || typed != "654321" {
		t.Fatalf("happy: tag=%q typed=%q err=%v", tag, typed, err)
	}
	// Tab moved while owner fetched the code: never typed.
	if _, typed, err := run(func() (string, error) { return "654321", nil }, []error{nil, errors.New("moved")}); err == nil || typed != "" {
		t.Fatalf("moved tab: typed=%q err=%v", typed, err)
	}
	// Origin already wrong: owner is never even asked.
	asked := false
	if _, typed, err := run(func() (string, error) { asked = true; return "654321", nil }, []error{errors.New("wrong")}); err == nil || typed != "" || asked {
		t.Fatalf("wrong origin: typed=%q asked=%v err=%v", typed, asked, err)
	}
	// Ask timeout/decline: never typed, error carries no code.
	if _, typed, err := run(func() (string, error) { return "", context.DeadlineExceeded }, []error{nil, nil}); err == nil || typed != "" {
		t.Fatalf("timeout: typed=%q err=%v", typed, err)
	}
	// Script: code-field-only guard present, literals JSON-quoted.
	s := enterCodeScript649("#code", "https://example.com", "654321")
	for _, want := range []string{"one-time-code", "password", "654321", "#code", "https://example.com"} {
		if !strings.Contains(s, want) {
			t.Fatalf("script missing %q", want)
		}
	}
}
