package tools

import (
	"strings"
	"testing"
	"time"
)

// r657: decline phrases must abort, never type. Code-shaped
// declines (batil/nope/abort) and Bengali replies passed the
// 4-12 alnum shape in r649 and were typed into the field.
func TestDeclineGuard657(t *testing.T) {
	declines := []string{
		"no", "No!", "nope", "nah", "never", "cancel", "Cancel.",
		"cancel please", "please cancel it", "no thanks", "no thank you",
		"abort", "quit", "stop it", "decline", "skip", "dont", "don't",
		"do not", "not now", "forget it",
		"na", "batil", "batil koro", "bondho koro", "koro na", "korona",
		"chai na", "lagbe na", "hobe na", "bad dao", "thak",
		"না", "বাতিল", "বাতিল করো", "বন্ধ করো", "করো না", "চাই না",
		"লাগবে না", "হবে না", "বাদ দাও", "থাক", "👎", "❌",
	}
	for _, raw := range declines {
		code, err := validateOwnerCode649(raw)
		if err == nil || code != "" {
			t.Errorf("decline %q = %q,%v want refusal, nothing typed", raw, code, err)
		}
		if err != nil && !strings.Contains(err.Error(), "declined") {
			t.Errorf("decline %q error %q want declined wording", raw, err)
		}
	}
	// Innocents: real codes, including ones starting with a
	// decline word, still pass unchanged.
	for raw, want := range map[string]string{
		"123456": "123456", "123 456": "123456", "AB12CD": "AB12CD",
		"no1234": "no1234", "cancel1": "cancel1", "batil123": "batil123",
		"na1234": "na1234", "stop99": "stop99",
	} {
		code, err := validateOwnerCode649(raw)
		if err != nil || code != want {
			t.Errorf("code %q = %q,%v want %q", raw, code, err, want)
		}
	}
	// Decline through the handoff spends it and types nothing:
	// answer returns no code material.
	now := time.Unix(1_700_000_000, 0)
	h, err := beginCodeHandoff649(42, "https://example.com", "#code", now)
	if err != nil {
		t.Fatal(err)
	}
	if code, err := h.answer649(42, "https://example.com", "বাতিল করো", now); err == nil || code != "" {
		t.Fatalf("handoff decline = %q,%v want refusal", code, err)
	}
}

// r657: multi-box split OTP. The in-page script must detect
// maxlength=1 sibling boxes, validate ALL before filling ANY,
// distribute one char per box, and report counts only. Single
// field path stays. Wiring pin: execute path still calls the
// script builder (no orphan helper).
func TestMultiBoxScript657(t *testing.T) {
	s := enterCodeScript649("#otp1", "https://example.com", "654321")
	for _, want := range []string{
		"maxLength", // single-char box detection
		"boxes",     // distribution path
		"value[i]",  // one char per box
		"held",      // count-only verification
		"one-time-code",
		"password", // credential refusal kept
		"location.origin !== expectOrigin",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("script missing %q", want)
		}
	}
	if strings.Contains(s, "want exactly 1") {
		t.Error("script still refuses multi-element selector outright")
	}
	// Count mismatch must refuse before any fill: the guard
	// text exists and precedes the first setter call.
	guard := strings.Index(s, "boxes.length !== value.length")
	setter := strings.Index(s, "setValue(box, value[i])")
	if guard < 0 || setter < 0 || guard > setter {
		t.Errorf("count guard (%d) must precede fill (%d)", guard, setter)
	}
}

// r664: Vega 72413c82 — decline escapes typed, cross-group
// fill, held false-ok.
func TestCodeHandoffVega664(t *testing.T) {
	for _, raw := range []string{
		"no-thanks", "batil-koro", "cancel-please",
		"thank you", "please", "leave", "koro", "chai",
		"lagbe", "hobe", "karo",
		"cancel this", "ami batil chai",
		"no 123456", "cancel 1234", "123456 no", "code 123456",
	} {
		if code, err := validateOwnerCode649(raw); err == nil || code != "" {
			t.Errorf("decline escape %q = %q,%v want refusal, nothing typed", raw, code, err)
		}
	}
	for raw, want := range map[string]string{
		"no1234": "no1234", "cancel1": "cancel1", "batil123": "batil123",
		"123 456": "123456", "12-34-56": "123456",
		"AB12CD": "AB12CD", "AB-12": "AB12",
	} {
		if code, err := validateOwnerCode649(raw); err != nil || code != want {
			t.Errorf("code %q = %q,%v want %q", raw, code, err, want)
		}
	}
	s := enterCodeScript649("#otp1", "https://example.com", "654321")
	// Cross-group: discovery must stop at the first >=2-box
	// scope, never climb on while cand < code length.
	if strings.Contains(s, "cand.length >= value.length") {
		t.Error("script still climbs past first multi-box scope (cross-group fill)")
	}
	// Held must be recounted after all fills, not summed
	// during fill (handler clearing earlier boxes = false-ok).
	setter := strings.Index(s, "setValue(box, value[i])")
	recount := strings.Index(s, "boxes.reduce")
	if setter < 0 || recount < 0 || recount < setter {
		t.Errorf("held recount (%d) must follow fill (%d)", recount, setter)
	}
	if strings.Contains(s, "held +=") {
		t.Error("script still sums held during fill")
	}
}
