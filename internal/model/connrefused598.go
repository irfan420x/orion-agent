package model

import (
	"errors"
	"net/http"
	"syscall"
)

// connrefused598: connection-refused and unreachable-host dial faults,
// plus HTTP 408, are transient provider failures.
//
// A local provider that is down or mid-restart — the or-free
// aggregator on 127.0.0.1:8791, a local ollama — answers dials with
// ECONNREFUSED; a host that vanished from the network answers
// EHOSTUNREACH/ENETUNREACH, and a dial that never completes answers
// ETIMEDOUT. None of these say anything about the request: the next
// attempt (after backoff, the endpoint may be back) or the next
// provider in the chain can plausibly succeed. Before this slice
// they were neither retried nor failed over, so one down local
// process killed the whole turn even with a fallback configured.
//
// HTTP 408 Request Timeout is the status-code twin: the server
// timed out waiting for the request, so the request was not
// processed and a retry/failover cannot double-apply it.
//
// Pure predicates only — no OS calls. The syscall constants exist on
// Windows as WSA aliases, the same pattern the existing
// ECONNRESET/EPIPE/ECONNABORTED wiring relies on, so this core is
// platform-independent and the retry/classify call sites stay thin.

// isConnRefused598 reports whether err is a dial fault against an
// endpoint that is down or unreachable (as opposed to a reset of an
// established connection, which the older wiring already covers).
func isConnRefused598(err error) bool {
	return errors.Is(err, syscall.ECONNREFUSED) ||
		errors.Is(err, syscall.ETIMEDOUT) ||
		errors.Is(err, syscall.EHOSTUNREACH) ||
		errors.Is(err, syscall.ENETUNREACH)
}

// isRequestTimeout598 reports whether status is HTTP 408.
func isRequestTimeout598(status int) bool {
	return status == http.StatusRequestTimeout
}
