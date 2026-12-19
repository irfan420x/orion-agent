package model

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"syscall"
	"testing"
)

// connrefused598: a down local provider (or-free aggregator, ollama)
// answers ECONNREFUSED, and a server that timed out waiting for the
// request answers 408. Both are transient: retry with backoff, then
// fail over. Before this slice both classified FailoverNone and were
// not retried, so the turn died outright.
func TestConnRefused598ClassifyTransient(t *testing.T) {
	refused := &url.Error{Op: "Post", URL: "http://127.0.0.1:8791/v1/chat/completions",
		Err: &net.OpError{Op: "dial", Net: "tcp",
			Err: &os.SyscallError{Syscall: "connect", Err: syscall.ECONNREFUSED}}}
	cases := []struct {
		name string
		err  error
	}{
		{"refused url.Error chain", refused},
		{"refused wrapped", fmt.Errorf("step 3: %w", syscall.ECONNREFUSED)},
		{"etimedout", fmt.Errorf("dial: %w", syscall.ETIMEDOUT)},
		{"ehostunreach", fmt.Errorf("dial: %w", syscall.EHOSTUNREACH)},
		{"enetunreach", fmt.Errorf("dial: %w", syscall.ENETUNREACH)},
		{"http 408", &APIError{Provider: "or-free", Status: 408}},
	}
	for _, tc := range cases {
		if got := ClassifyProviderError(tc.err); got != FailoverTransient {
			t.Errorf("%s: ClassifyProviderError = %v, want transient", tc.name, got)
		}
	}
	if got := FailoverTransient.Cooldown().Seconds(); got != 60 {
		t.Errorf("transient cooldown = %vs, want 60s bench", got)
	}
}

func TestConnRefused598Retryable(t *testing.T) {
	refused := &url.Error{Op: "Post", URL: "http://127.0.0.1:8791/v1/chat/completions",
		Err: &net.OpError{Op: "dial", Net: "tcp",
			Err: &os.SyscallError{Syscall: "connect", Err: syscall.ECONNREFUSED}}}
	for _, err := range []error{refused, syscall.ETIMEDOUT, syscall.EHOSTUNREACH, syscall.ENETUNREACH} {
		if !isRetryableTransportError(err) {
			t.Errorf("isRetryableTransportError(%v) = false, want true", err)
		}
	}
	if !isRetryableStatus(408) {
		t.Error("isRetryableStatus(408) = false, want true")
	}
}

// Config faults and caller faults stay fail-closed: the slice must not
// widen retry/failover to DNS, TLS, or 4xx caller errors.
func TestConnRefused598FailClosedUnchanged(t *testing.T) {
	dns := &net.DNSError{Err: "no such host", Name: "bad.invalid", IsNotFound: true}
	if got := ClassifyProviderError(dns); got != FailoverNone {
		t.Errorf("DNS classify = %v, want none", got)
	}
	if isRetryableTransportError(dns) {
		t.Error("DNS retryable = true, want false")
	}
	for _, status := range []int{400, 409, 422} {
		if got := ClassifyProviderError(&APIError{Provider: "p", Status: status}); got != FailoverNone {
			t.Errorf("status %d classify = %v, want none", status, got)
		}
		if isRetryableStatus(status) {
			t.Errorf("isRetryableStatus(%d) = true, want false", status)
		}
	}
	if isRetryableTransportError(errors.New("boom")) {
		t.Error("unknown error retryable = true, want false")
	}
	if got := ClassifyProviderError(errors.New("boom")); got != FailoverNone {
		t.Errorf("unknown classify = %v, want none", got)
	}
}
