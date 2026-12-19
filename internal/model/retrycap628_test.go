package model

import (
	"net/http"
	"testing"
	"time"
)

// TestRetryDelayHugeRetryAfterClampsBeforeOverflow: a provider
// Retry-After in seconds large enough that secs*time.Second
// overflows int64 nanoseconds must still clamp to maxRetryAfter,
// never wrap negative (which sleepBackoff fires immediately,
// hammering a rate-limited provider). Boundary values around the
// overflow point (~9.22e9s) and int64 max included.
func TestRetryDelayHugeRetryAfterClampsBeforeOverflow(t *testing.T) {
	for _, v := range []string{
		"31",                  // just above cap
		"9223372036",          // largest secs that cannot overflow
		"9223372037",          // first overflowing secs
		"10000000000",         // wraps negative pre-fix
		"9223372036854775807", // int64 max
	} {
		resp := &http.Response{Header: http.Header{"Retry-After": []string{v}}}
		if got := retryDelay(resp, 0); got != maxRetryAfter {
			t.Errorf("Retry-After %s: delay = %v, want capped %v", v, got, maxRetryAfter)
		}
	}
	// In-range values unchanged.
	resp := &http.Response{Header: http.Header{"Retry-After": []string{"30"}}}
	if got := retryDelay(resp, 0); got != 30*time.Second {
		t.Errorf("Retry-After 30: delay = %v, want 30s", got)
	}
	resp.Header.Set("Retry-After", "0")
	if got := retryDelay(resp, 0); got != 0 {
		t.Errorf("Retry-After 0: delay = %v, want 0", got)
	}
}
