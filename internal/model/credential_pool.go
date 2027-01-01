// Credential pool / rotation (P2-4).
//
// A provider may carry several API keys (ProviderConfig.APIKey
// first, then APIKeys). When a request is rejected for a reason
// that is about the credential itself — auth (401/403, the
// FailoverAuth class) or rate limit (429, FailoverRateLimit) —
// the same request is retried with the next key instead of
// failing the turn. Rotation happens INSIDE the provider, before
// provider failover: the agent's fallback chain only sees the
// error once every key has been rejected (or a non-rotating
// error occurs), and classifies/benches it exactly as before.
//
// Bounds and ordering:
//
//   - At most one attempt per key per request. A 429 with another
//     key untried rotates immediately — it does not wait out the
//     throttled key's Retry-After, because the next key is a
//     different credential and is not the one being throttled.
//     Only when no key remains does the pre-existing same-key
//     429/5xx retry-with-backoff apply, so a single-key provider
//     behaves byte-for-byte as before.
//   - Non-credential errors never rotate: 400/402/404 (the next
//     key would get the same answer; 402 billing is deliberately
//     not rotated — the brief scopes rotation to auth/rate-limit
//     and the failover chain already handles billing), 5xx and
//     transport faults (the existing same-key retry handles
//     them; the endpoint, not the key, is sick).
//   - Stickiness, no cooldown table: the pool remembers the last
//     key the provider did not reject for auth/rate-limit and
//     starts the next request there, so a revoked first key is
//     not paid for on every turn. A rejected key is not benched
//     on a timer — it is tried again only when rotation wraps
//     back to it (every later key also rejected), which is also
//     how a recovered 429 key re-enters service. When every key
//     is rejected the start point is unchanged, so the next
//     request retries the pool in the same order.
//   - Keyless providers (or-free, custom without a key, ollama)
//     have an empty pool: one attempt, no credential header,
//     exactly as before.
//
// The pool is safe for concurrent use: the daemon serves chats
// concurrently through one provider instance. Rotation is logged
// with the provider name and key indices only — never key
// material.
package model

import (
	"log"
	"net/http"
	"os"
	"sync"
)

// modelLogger is the model package's log sink (stderr, like the
// other packages' loggers; under systemd it lands in the
// journal). Rotation lines go here.
var modelLogger = log.New(os.Stderr, "orion/model: ", log.LstdFlags)

// credentialPool is one provider's ordered keys plus the sticky
// start index. keys is immutable after construction; current is
// guarded by mu.
type credentialPool struct {
	provider string
	keys     []string
	// logf receives rotation events. A field (not a direct
	// logger call) so tests can capture the line and prove it
	// carries indices only.
	logf func(format string, args ...any)

	mu      sync.Mutex
	current int
}

// newCredentialPool builds the pool for a provider from its
// config. The keys are normalised by ProviderConfig.Keys.
func newCredentialPool(provider string, cfg ProviderConfig) *credentialPool {
	return &credentialPool{
		provider: provider,
		keys:     cfg.Keys(),
		logf:     modelLogger.Printf,
	}
}

// isRotatingStatus reports whether a response status rejects the
// credential itself and another key may succeed: 401/403 (auth)
// and 429 (rate limit) — the FailoverAuth/FailoverRateLimit
// statuses of ClassifyProviderError. Everything else (400, 402,
// 404, 5xx, transport faults) follows the existing handling and
// never consumes the next key.
func isRotatingStatus(status int) bool {
	// 402 included (Irfan 2027-01-01, no provider-limit stop):
	// billing is per-key/account, another key may have balance —
	// try every alternative before failing over/stopping.
	return status == http.StatusUnauthorized ||
		status == http.StatusForbidden ||
		status == http.StatusPaymentRequired ||
		status == http.StatusTooManyRequests
}

// order returns the key indices to try for one request, starting
// at the sticky current index and wrapping so every key is tried
// at most once. A keyless (or nil) pool returns [-1]: one
// attempt with no credential.
func (p *credentialPool) order() []int {
	if p == nil || len(p.keys) == 0 {
		return []int{-1}
	}
	p.mu.Lock()
	start := p.current
	p.mu.Unlock()
	if start < 0 || start >= len(p.keys) {
		start = 0
	}
	order := make([]int, 0, len(p.keys))
	for i := 0; i < len(p.keys); i++ {
		order = append(order, (start+i)%len(p.keys))
	}
	return order
}

// keyAt returns the key for an order index ("" for the keyless
// -1 sentinel or a nil pool).
func (p *credentialPool) keyAt(idx int) string {
	if p == nil || idx < 0 || idx >= len(p.keys) {
		return ""
	}
	return p.keys[idx]
}

// currentKey returns the sticky key ("" when keyless). Used for
// one-shot requests that do not rotate (the /models probe).
func (p *credentialPool) currentKey() string {
	if p == nil || len(p.keys) == 0 {
		return ""
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.current < 0 || p.current >= len(p.keys) {
		return p.keys[0]
	}
	return p.keys[p.current]
}

// noteRotation logs a rotation from one key index to the next.
// Indices are 1-based in the log (key 1/2 -> key 2/2) to match
// how an operator counts the configured list. No key material
// is ever logged.
func (p *credentialPool) noteRotation(from, to, status int) {
	if p == nil || p.logf == nil {
		return
	}
	p.logf("provider %s: credential rotation: key %d/%d rejected with status %d; retrying with key %d/%d",
		p.provider, from+1, len(p.keys), status, to+1, len(p.keys))
}

// markAccepted records idx as the sticky start key: the provider
// answered without rejecting this credential for auth/rate-limit
// (any other status, including a 400 or a final 5xx, proves the
// key itself was not the problem).
func (p *credentialPool) markAccepted(idx int) {
	if p == nil || idx < 0 || idx >= len(p.keys) {
		return
	}
	p.mu.Lock()
	p.current = idx
	p.mu.Unlock()
}
