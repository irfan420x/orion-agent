// Package model provider factory and shared HTTP helpers.
package model

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

const (
	defaultOpenAIBaseURL     = "https://api.openai.com/v1"
	defaultDeepSeekBaseURL   = "https://api.deepseek.com/v1"
	defaultAnthropicBaseURL  = "https://api.anthropic.com/v1"
	defaultOpenRouterBaseURL = "https://openrouter.ai/api/v1"
	defaultOllamaBaseURL     = "http://localhost:11434"

	defaultOpenAIModel     = "gpt-4o-mini"
	defaultDeepSeekModel   = "deepseek-flash"
	defaultAnthropicModel  = "claude-sonnet-4-5"
	defaultOpenRouterModel = "deepseek/deepseek-chat"
	defaultORFreeModel     = "or-free"
	defaultORFreeBaseURL   = "http://127.0.0.1:8791/v1"
	defaultOllamaModel     = "llama3.1"

	maxAttempts    = 3
	errBodyExcerpt = 500
	// maxResponseBytes caps a non-streaming response body. A body
	// larger than this is reported as a truncation error instead of
	// being silently cut and mis-decoded as JSON.
	maxResponseBytes = 4 << 20
	// maxRetryAfter caps a server-supplied Retry-After delay so a
	// malicious or confused server cannot stall a call for minutes.
	maxRetryAfter = 30 * time.Second
)

var backoffDelays = []time.Duration{100 * time.Millisecond, 200 * time.Millisecond, 400 * time.Millisecond}

// --- Timeout design (Audit 2 §6) ---------------------------------------
//
// One stalled attempt used to eat the whole agent step: the per-attempt
// HTTP client timeout (120s) was the same as the step context (120s),
// so a hung DeepSeek call left the agent with nothing — no time to
// retry, no time to report a clear error. The three timeouts below
// are DISTINCT, one per failure mode, and they nest:
//
//		connectTimeout  <  progressTimeout  <  totalTimeout  <  step timeout (120s)
//
//	  - connectTimeout (dial / TLS handshake) fails fast when the
//	    endpoint is unreachable or black-holed: a TCP connect or TLS
//	    handshake that normally takes well under a second gets 10s,
//	    which is generous for a cold route and still an order of
//	    magnitude faster than the old 120s stall.
//	  - progressTimeout (first byte AND mid-stream silence) is the key
//	    mechanism. It is a PROGRESS timeout, not a wall-clock one: any
//	    byte that arrives resets the window, so a reasoning model that
//	    streams slowly but STEADILY is never killed, however long the
//	    whole response takes. Only a stream that goes completely silent
//	    for the full window is aborted. 60s is deliberately generous:
//	    reasoning models (DeepSeek reasoner, Claude extended thinking)
//	    can pause for tens of seconds between bursts — under load,
//	    time-to-first-token alone can reach ~30s — and killing a live
//	    turn for a 30s pause would be worse than waiting. A 60s
//	    silence, by contrast, means the server or a proxy is stuck,
//	    not thinking. It is enforced twice: the transport's
//	    ResponseHeaderTimeout bounds the wait for the first byte
//	    (headers), and progressReader bounds the wait between body
//	    reads (chunks).
//	  - totalTimeout is the outer bound for one whole Chat or Stream
//	    invocation, INCLUDING its internal retries, backoff and any
//	    Chat fallback. 100s sits inside the agent step's 120s
//	    (internal/core: defaultTimeoutSeconds) with 20s to spare, so
//	    the provider returns a clear timeout error while the step
//	    still has time to record it and reply, instead of the step
//	    context killing the call mid-flight with a bare
//	    context.DeadlineExceeded. If the step budget ever grows,
//	    totalTimeout should grow with it; it must always stay below
//	    the step timeout. The caller's own context remains the final
//	    outer bound: a shorter caller deadline always wins.
//
// The values are package-level vars (not consts) so tests can tune
// them against fake slow servers without waiting out production
// values. They are read at call time, except for the transport
// fields, which are fixed when the client is built — a test that
// changes connectTimeout or progressTimeout must rebuild the client
// with newSharedHTTPClient() (see setTestTimeouts in the tests).
// Production code never changes them.
var (
	connectTimeout  = 10 * time.Second
	progressTimeout = 60 * time.Second
	totalTimeout    = 100 * time.Second
)

// newSharedHTTPClient builds the HTTP client shared by all providers
// from the current timeout vars. The transport bounds the dial and
// TLS handshake with connectTimeout and the wait for response headers
// with progressTimeout (the first-byte half of the progress timeout;
// the body half is progressReader, applied per response). There is
// deliberately NO http.Client.Timeout here: the per-call deadline is
// totalTimeout, applied as a context by doWithRetry/doStreamRequest
// (and by Stream for the whole streaming call) so it is read at call
// time, covers retries and backoff, and stays tunable in tests — a
// Client.Timeout is fixed when the client is built and would be a
// second, per-attempt wall-clock bound that a slow-but-steady stream
// must never hit.
func newSharedHTTPClient() *http.Client {
	return &http.Client{
		Transport: &http.Transport{
			// ProxyFromEnvironment is load-bearing: this VM reaches
			// the internet only through an egress proxy
			// (HTTPS_PROXY). A custom Transport with Proxy == nil
			// means NO proxy, so direct connections fail with
			// "tls: first record does not look like a TLS
			// handshake" — the old DefaultTransport was
			// proxy-aware and this must stay that way.
			Proxy: http.ProxyFromEnvironment,
			// The dial timeout is read from the var on every dial,
			// so a tuned connectTimeout takes effect immediately.
			DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
				d := &net.Dialer{Timeout: connectTimeout}
				return d.DialContext(ctx, network, address)
			},
			TLSHandshakeTimeout:   connectTimeout,
			ResponseHeaderTimeout: progressTimeout,
		},
	}
}

// sharedHTTPClient is used by all providers.
var sharedHTTPClient = newSharedHTTPClient()

// NewProvider builds the provider named by cfg.Name. The core never
// hardcodes a provider; selection happens only here, from config.
func NewProvider(cfg ProviderConfig) (Provider, error) {
	// Free-pool router (M-H4): openrouter-only, opt-in. Enabled
	// anywhere else is a config error, never silently ignored —
	// the operator believes a never-paid router is in force.
	if cfg.FreePool.Enabled && strings.ToLower(strings.TrimSpace(cfg.Name)) != "openrouter" {
		return nil, fmt.Errorf("free_pool is only supported on the openrouter provider (provider %q cannot run the native free-pool router)", cfg.Name)
	}
	if err := ValidateFreePool(cfg.Name, cfg.FreePool); err != nil {
		return nil, err
	}
	switch strings.ToLower(strings.TrimSpace(cfg.Name)) {
	case "openai":
		if len(cfg.Keys()) == 0 {
			return nil, fmt.Errorf("openai: API key is required (set ProviderConfig.APIKey or APIKeys)")
		}
		if strings.TrimSpace(cfg.BaseURL) == "" {
			cfg.BaseURL = defaultOpenAIBaseURL
		}
		if strings.TrimSpace(cfg.Model) == "" {
			cfg.Model = defaultOpenAIModel
		}
		return &openAIProvider{cfg: cfg, client: sharedHTTPClient, pool: newCredentialPool("openai", cfg)}, nil
	case "deepseek":
		// DeepSeek's API is OpenAI-compatible: same /chat/completions
		// wire format, reached at its own base URL. It reuses the
		// OpenAI-compatible client with DeepSeek's name so errors and
		// Name() are labelled correctly.
		if len(cfg.Keys()) == 0 {
			return nil, fmt.Errorf("deepseek: API key is required (set ProviderConfig.APIKey or APIKeys)")
		}
		if strings.TrimSpace(cfg.BaseURL) == "" {
			cfg.BaseURL = defaultDeepSeekBaseURL
		}
		if strings.TrimSpace(cfg.Model) == "" {
			cfg.Model = defaultDeepSeekModel
		}
		return &openAIProvider{name: "deepseek", cfg: cfg, client: sharedHTTPClient, pool: newCredentialPool("deepseek", cfg)}, nil
	case "openrouter":
		// OpenRouter is OpenAI-compatible: same /chat/completions
		// wire format, reached at its own base URL. It reuses the
		// OpenAI-compatible client with OpenRouter's name so errors
		// and Name() are labelled correctly, and so the model id
		// (vendor/model, e.g. deepseek/deepseek-chat) is passed
		// through unchanged.
		if len(cfg.Keys()) == 0 {
			return nil, fmt.Errorf("openrouter: API key is required (set ProviderConfig.APIKey or APIKeys)")
		}
		if strings.TrimSpace(cfg.BaseURL) == "" {
			cfg.BaseURL = defaultOpenRouterBaseURL
		}
		if strings.TrimSpace(cfg.Model) == "" {
			cfg.Model = defaultOpenRouterModel
		}
		if cfg.FreePool.Enabled {
			// Native free-pool router (M-H4): cfg.Model is the
			// pinned model and is NOT attempted while the pool
			// is on — only catalog-verified 0/0 models are.
			return newFreePoolProvider(cfg, sharedHTTPClient)
		}
		return &openAIProvider{name: "openrouter", cfg: cfg, client: sharedHTTPClient, pool: newCredentialPool("openrouter", cfg)}, nil
	case "or-free":
		// or-free is the LOCAL aggregator (orfree.service on the
		// laptop, 127.0.0.1:8791): the virtual model "or-free"
		// cascades across all live OpenRouter free models — the
		// aggregator rebuilds the pool from the live catalog,
		// orders tool-capable first, cools down models that
		// 429/402/404/5xx, and retries (server-side fallback +
		// rotation). It holds the OpenRouter key, so Orion needs
		// none here; the call needs no Authorization header.
		// Like ollama, it is local and needs no API key.
		if strings.TrimSpace(cfg.BaseURL) == "" {
			cfg.BaseURL = defaultORFreeBaseURL
		}
		if strings.TrimSpace(cfg.Model) == "" {
			cfg.Model = defaultORFreeModel
		}
		return &openAIProvider{name: "or-free", cfg: cfg, client: sharedHTTPClient, pool: newCredentialPool("or-free", cfg)}, nil
	case "custom":
		// custom is a generic OpenAI-compatible endpoint the
		// operator supplies entirely by config (P2-1): base URL
		// and model are required — there is no default endpoint
		// or model to fall back to — and the API key is
		// optional, so a local endpoint (e.g. the aggregator at
		// 127.0.0.1:8791) works keyless while a hosted one can
		// be given a key, sent as Bearer like the other
		// OpenAI-compatible providers. Exactly one custom entry
		// exists (config's knownProviders gates the name).
		if strings.TrimSpace(cfg.BaseURL) == "" {
			return nil, fmt.Errorf("custom: base_url is required (set providers.custom.base_url to the OpenAI-compatible endpoint)")
		}
		if strings.TrimSpace(cfg.Model) == "" {
			return nil, fmt.Errorf("custom: model is required (set providers.custom.model)")
		}
		return &openAIProvider{name: "custom", cfg: cfg, client: sharedHTTPClient, pool: newCredentialPool("custom", cfg)}, nil
	case "anthropic":
		if len(cfg.Keys()) == 0 {
			return nil, fmt.Errorf("anthropic: API key is required (set ProviderConfig.APIKey or APIKeys)")
		}
		if strings.TrimSpace(cfg.BaseURL) == "" {
			cfg.BaseURL = defaultAnthropicBaseURL
		}
		if strings.TrimSpace(cfg.Model) == "" {
			cfg.Model = defaultAnthropicModel
		}
		return &anthropicProvider{cfg: cfg, client: sharedHTTPClient, pool: newCredentialPool("anthropic", cfg)}, nil
	case "ollama":
		// Ollama is local and needs no API key.
		if strings.TrimSpace(cfg.BaseURL) == "" {
			cfg.BaseURL = defaultOllamaBaseURL
		}
		if strings.TrimSpace(cfg.Model) == "" {
			cfg.Model = defaultOllamaModel
		}
		return &ollamaProvider{cfg: cfg, client: sharedHTTPClient}, nil
	default:
		return nil, fmt.Errorf("unknown provider %q: supported providers are openai, deepseek, anthropic, ollama, openrouter, or-free, custom", cfg.Name)
	}
}

// isRetryableStatus reports whether a status code is worth retrying.
func isRetryableStatus(status int) bool {
	// 408 (connrefused598): the server timed out waiting for the
	// request, so it was not processed and a retry is safe.
	return status == http.StatusTooManyRequests || isRequestTimeout598(status) || status >= 500
}

// sleepBackoff waits d unless ctx is done first.
func sleepBackoff(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// retryDelay returns how long to wait before the next attempt after a
// retryable response: the server's Retry-After header when present and
// parseable (seconds, or an HTTP date), capped at maxRetryAfter, else
// the exponential backoff for this attempt.
func retryDelay(resp *http.Response, attempt int) time.Duration {
	if resp != nil {
		if v := strings.TrimSpace(resp.Header.Get("Retry-After")); v != "" {
			if secs, err := strconv.Atoi(v); err == nil && secs >= 0 {
				// Clamp BEFORE converting: secs*time.Second
				// overflows int64 nanoseconds for secs > ~9.22e9
				// and wraps negative, which would slip past the
				// cap and retry instantly against a provider
				// that just said wait.
				if secs > int(maxRetryAfter/time.Second) {
					return maxRetryAfter
				}
				return time.Duration(secs) * time.Second
			}
			if t, err := http.ParseTime(v); err == nil {
				d := time.Until(t)
				if d < 0 {
					d = 0
				}
				if d > maxRetryAfter {
					d = maxRetryAfter
				}
				return d
			}
		}
	}
	if attempt < len(backoffDelays) {
		return backoffDelays[attempt]
	}
	return backoffDelays[len(backoffDelays)-1]
}

// isRetryableTransportError reports whether a failed HTTP round trip is
// worth retrying. Transient faults (timeouts, connection resets, an
// unexpected EOF) may self-heal; configuration faults never do, so DNS
// failures and TLS/certificate errors are not retried — retrying them
// only burns the attempt budget and delays a clear error.
func isRetryableTransportError(err error) bool {
	if err == nil {
		return false
	}
	var urlErr *url.Error
	if errors.As(err, &urlErr) {
		err = urlErr.Unwrap()
		if err == nil {
			return false
		}
	}
	// DNS and TLS failures are configuration errors, not transient.
	var dnsErr *net.DNSError
	if errors.As(err, &dnsErr) {
		return false
	}
	var certErr *tls.CertificateVerificationError
	if errors.As(err, &certErr) {
		return false
	}
	var recordErr tls.RecordHeaderError
	if errors.As(err, &recordErr) {
		return false
	}
	var x509Err x509.CertificateInvalidError
	if errors.As(err, &x509Err) {
		return false
	}
	var unknownAuthority x509.UnknownAuthorityError
	if errors.As(err, &unknownAuthority) {
		return false
	}
	var hostnameErr x509.HostnameError
	if errors.As(err, &hostnameErr) {
		return false
	}
	// Timeouts and reset/aborted connections may self-heal.
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return true
	}
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return true
	}
	if errors.Is(err, syscall.ECONNRESET) || errors.Is(err, syscall.EPIPE) || errors.Is(err, syscall.ECONNABORTED) {
		return true
	}
	// A down/unreachable endpoint (connrefused598) may be back
	// after backoff — a local aggregator mid-restart refuses
	// dials for a few seconds, then answers.
	if isConnRefused598(err) {
		return true
	}
	return false
}

// progressTimeoutError is returned by progressReader when a response
// body goes silent for progressTimeout. It implements net.Error with
// Timeout() == true, so the existing retry policy — which retries
// timeouts and treats them as transient — applies to a stalled body
// without any special-casing, and so callers can recognise it with
// errors.As / isProgressTimeout.
type progressTimeoutError struct {
	// timeout is the silence window that elapsed with no bytes.
	timeout time.Duration
}

func (e *progressTimeoutError) Error() string {
	return fmt.Sprintf("no response data for %s (progress timeout: the provider stopped sending bytes)", e.timeout)
}

// Timeout reports true: a stalled provider is a timeout, not a
// permanent failure.
func (e *progressTimeoutError) Timeout() bool { return true }

// Temporary reports true: the stall may clear on retry.
func (e *progressTimeoutError) Temporary() bool { return true }

// isProgressTimeout reports whether err (or anything it wraps) is a
// progress timeout.
func isProgressTimeout(err error) bool {
	var pte *progressTimeoutError
	return errors.As(err, &pte)
}

// readResult is one chunk (or terminal error) delivered by the
// progressReader pump to the consuming Read.
type readResult struct {
	data []byte
	err  error
}

// progressReader wraps a response body and aborts reads that go silent
// for the configured window: if no bytes arrive within timeout, Read
// returns a *progressTimeoutError and the body is closed.
//
// Progress, not wall-clock, is the signal: every byte that arrives
// resets the window, so a reasoning model that streams slowly but
// steadily is never killed however long the whole response takes —
// only a stream that goes completely silent for the full window is
// aborted. The total wall-clock bound is the call context's
// totalTimeout, applied separately by the shared helpers.
//
// One pump goroutine runs per body. The pump owns its read buffer and
// hands completed chunks to Read over a channel, so no buffer is ever
// shared with a caller that may have moved on after a timeout. Close
// unblocks the pump; the pump also exits on its own once the
// underlying body reports an error or EOF, so a fully-read body
// leaves no goroutine behind.
type progressReader struct {
	rc      io.ReadCloser
	timeout time.Duration

	ch   chan readResult
	done chan struct{}

	// buf holds bytes already received but not yet consumed because
	// the caller's Read buffer was smaller than the chunk. pendingErr
	// holds a terminal error that arrived with a final chunk: the
	// bytes are delivered first, the error on the next Read, per the
	// io.Reader contract. Both are touched only by the consuming
	// goroutine.
	buf        []byte
	pendingErr error

	closeOnce sync.Once
}

// newProgressReader wraps rc so reads abort after timeout of silence.
// The timeout is read from progressTimeout at wrap time.
func newProgressReader(rc io.ReadCloser) io.ReadCloser {
	pr := &progressReader{
		rc:      rc,
		timeout: progressTimeout,
		ch:      make(chan readResult),
		done:    make(chan struct{}),
	}
	go pr.pump()
	return pr
}

// pump reads the underlying body and forwards each chunk. It exits
// when the body ends/errors, or when Close signals done.
func (pr *progressReader) pump() {
	buf := make([]byte, 32*1024)
	for {
		n, err := pr.rc.Read(buf)
		var data []byte
		if n > 0 {
			data = make([]byte, n)
			copy(data, buf[:n])
		}
		select {
		case pr.ch <- readResult{data: data, err: err}:
		case <-pr.done:
			return
		}
		if err != nil {
			return
		}
	}
}

// Read returns bytes already received, or waits for the next chunk
// until the progress window elapses. A (0, nil) result from the body
// is not progress: the wait continues on the SAME timer rather than
// starting a fresh window, so a body that returns empty reads forever
// still trips the timeout.
func (pr *progressReader) Read(p []byte) (int, error) {
	if len(pr.buf) > 0 {
		n := copy(p, pr.buf)
		pr.buf = pr.buf[n:]
		return n, nil
	}
	if pr.pendingErr != nil {
		err := pr.pendingErr
		pr.pendingErr = nil
		return 0, err
	}
	timer := time.NewTimer(pr.timeout)
	defer timer.Stop()
	for {
		select {
		case res := <-pr.ch:
			if len(res.data) > 0 {
				n := copy(p, res.data)
				if n < len(res.data) {
					pr.buf = res.data[n:]
				}
				if res.err != nil {
					pr.pendingErr = res.err
				}
				return n, nil
			}
			if res.err != nil {
				return 0, res.err
			}
			// Empty read, no error, no progress: keep waiting
			// on the same timer.
			continue
		case <-timer.C:
			err := &progressTimeoutError{timeout: pr.timeout}
			pr.pendingErr = err
			// Closing the body unblocks the pump's Read so the
			// goroutine exits instead of leaking.
			pr.Close()
			return 0, err
		}
	}
}

// Close closes the underlying body and signals the pump to exit. It
// is idempotent: the body may be closed by the reader, the helpers,
// and the provider's stream loop on different paths.
func (pr *progressReader) Close() error {
	pr.closeOnce.Do(func() { close(pr.done) })
	return pr.rc.Close()
}

// readCappedBody reads resp.Body up to maxResponseBytes. A body larger
// than the cap is reported as an explicit truncation error instead of
// being silently cut (a cut body then fails JSON decoding with a
// misleading syntax error). The body is read through a progressReader,
// so a server that sends headers and then goes silent aborts with a
// progress timeout instead of hanging until the caller's deadline.
func readCappedBody(resp *http.Response, url string) ([]byte, error) {
	pr := newProgressReader(resp.Body)
	body, err := io.ReadAll(io.LimitReader(pr, maxResponseBytes+1))
	pr.Close()
	if err != nil {
		return nil, fmt.Errorf("reading response from %s: %w", url, err)
	}
	if len(body) > maxResponseBytes {
		return nil, fmt.Errorf("response from %s exceeded the %d byte limit and was truncated", url, maxResponseBytes)
	}
	return body, nil
}

// doWithRetry performs one HTTP request with up to maxAttempts attempts,
// retrying only on 429/5xx responses and retryable transport errors,
// with exponential backoff (100ms, 200ms, 400ms) that honours the
// server's Retry-After header on 429/503 and ctx cancellation. The
// request body is re-sent on every attempt. It returns the final status
// code and body even for non-2xx responses; callers decide how to map
// those to errors. A non-nil error means no usable response was obtained.
//
// The whole call — every attempt, backoff and body read — is bounded
// by totalTimeout via a derived context, so retries can never push the
// call past the agent step's budget. A body that stalls mid-read
// aborts with a progress timeout, which is retryable like any other
// transient transport fault; a body that exceeds the size cap is not
// retried, since re-issuing the request would return the same
// oversized body.
func doWithRetry(ctx context.Context, client *http.Client, method, url string, headers map[string]string, body []byte) (int, []byte, error) {
	return doWithRetryPool(ctx, client, method, url, nil, func(string) map[string]string { return headers }, body, 0)
}

// doWithRetryPool is doWithRetry with credential rotation (P2-4):
// headersFor builds the headers for one key, and an auth (401/403)
// or rate-limit (429) response retries the same request with the
// next key in the pool — at most one attempt per key, rotating
// immediately rather than waiting out a throttled key's
// Retry-After. The pre-existing same-key retry (429/5xx and
// transport faults, with backoff) applies within each key, and a
// 429 reaches it only when no key remains, so a single-key or
// keyless provider behaves exactly as doWithRetry always has.
// Non-rotating statuses (400/402/404/5xx) never consume the next
// key. A nil pool is the keyless/static-headers case.
func doWithRetryPool(ctx context.Context, client *http.Client, method, url string, pool *credentialPool, headersFor func(key string) map[string]string, body []byte, attempts int) (int, []byte, error) {
	if attempts <= 0 {
		attempts = maxAttempts
	}
	if client == nil {
		client = sharedHTTPClient
	}
	ctx, cancel := context.WithTimeout(ctx, totalTimeout)
	defer cancel()
	var lastErr error
	order := pool.order()
	for ki, idx := range order {
		key := pool.keyAt(idx)
		for attempt := 0; attempt < attempts; attempt++ {
			if err := ctx.Err(); err != nil {
				return 0, nil, err
			}
			req, err := http.NewRequestWithContext(ctx, method, url, bytes.NewReader(body))
			if err != nil {
				return 0, nil, fmt.Errorf("building request to %s: %w", url, err)
			}
			for k, v := range headersFor(key) {
				req.Header.Set(k, v)
			}
			resp, err := client.Do(req)
			if err != nil {
				lastErr = fmt.Errorf("request to %s failed (attempt %d/%d): %w", url, attempt+1, attempts, err)
				if ctx.Err() != nil {
					return 0, nil, ctx.Err()
				}
				if attempt < attempts-1 && isRetryableTransportError(err) {
					if berr := sleepBackoff(ctx, backoffDelays[attempt]); berr != nil {
						return 0, nil, berr
					}
					continue
				}
				return 0, nil, lastErr
			}
			respBody, readErr := readCappedBody(resp, url)
			if readErr != nil {
				// A stalled or reset body is transient: retry the
				// request like a failed round trip. A truncation
				// error is not retried — the same oversized body
				// would come back.
				if attempt < attempts-1 && (isProgressTimeout(readErr) || isRetryableTransportError(readErr)) {
					lastErr = fmt.Errorf("request to %s failed reading the response (attempt %d/%d): %w", url, attempt+1, attempts, readErr)
					if berr := sleepBackoff(ctx, backoffDelays[attempt]); berr != nil {
						return 0, nil, berr
					}
					continue
				}
				return 0, nil, readErr
			}
			if isRotatingStatus(resp.StatusCode) && ki < len(order)-1 {
				// The credential was rejected and another key
				// is untried: rotate at once. This precedes
				// the 429 same-key retry below — waiting out
				// this key's Retry-After would only delay a
				// request a different key can serve now.
				pool.noteRotation(idx, order[ki+1], resp.StatusCode)
				break
			}
			if isRetryableStatus(resp.StatusCode) && attempt < attempts-1 {
				lastErr = fmt.Errorf("request to %s returned retryable status %d", url, resp.StatusCode)
				if berr := sleepBackoff(ctx, retryDelay(resp, attempt)); berr != nil {
					return 0, nil, berr
				}
				continue
			}
			if !isRotatingStatus(resp.StatusCode) {
				pool.markAccepted(idx)
			}
			return resp.StatusCode, respBody, nil
		}
	}
	if lastErr != nil {
		return 0, nil, lastErr
	}
	return 0, nil, fmt.Errorf("request to %s failed after %d attempts", url, attempts)
}

// doStreamRequest performs the setup request for a streaming call,
// retrying the setup (not mid-stream chunks) on 429/5xx responses —
// honouring Retry-After — and on retryable transport errors, with the
// same backoff as doWithRetry. Once a 2xx response is returned the
// caller owns resp.Body and no further retries happen: a stream that
// fails part-way through is reported, never silently restarted. A
// non-nil error means no usable response was obtained; a non-2xx final
// response is returned as resp (nil error) so the caller can report
// the provider's error body.
//
// The returned body is wrapped in a progressReader, so a stream that
// goes silent mid-way aborts the read with a progress timeout instead
// of hanging: the first-byte wait is bounded by the transport's
// ResponseHeaderTimeout, the wait between chunks by the reader.
// Callers close resp.Body as usual — closing the wrapper closes the
// underlying body and stops its pump goroutine.
//
// NOTE: unlike doWithRetry, this helper does NOT derive a totalTimeout
// context: the response body outlives the call, and cancelling a
// context derived here would kill the caller's stream the moment
// this function returned. The total bound for a streaming call is
// owned by the Stream functions, which derive one context with
// totalTimeout for the whole call (setup attempts, scan, fallback)
// and pass it in.
func doStreamRequest(ctx context.Context, client *http.Client, method, url string, headers map[string]string, body []byte) (*http.Response, error) {
	return doStreamRequestPool(ctx, client, method, url, nil, func(string) map[string]string { return headers }, body, 0)
}

// doStreamRequestPool is doStreamRequest with credential
// rotation (P2-4), on the same rules as doWithRetryPool: an auth
// (401/403) or rate-limit (429) setup response retries the setup
// with the next key, at most one attempt per key, before any
// chunk has flowed — so rotation can never duplicate streamed
// output. Once a response is returned the caller owns the body
// and no further rotation happens.
func doStreamRequestPool(ctx context.Context, client *http.Client, method, url string, pool *credentialPool, headersFor func(key string) map[string]string, body []byte, attempts int) (*http.Response, error) {
	if attempts <= 0 {
		attempts = maxAttempts
	}
	if client == nil {
		client = sharedHTTPClient
	}
	var lastErr error
	order := pool.order()
	for ki, idx := range order {
		key := pool.keyAt(idx)
		for attempt := 0; attempt < attempts; attempt++ {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			req, err := http.NewRequestWithContext(ctx, method, url, bytes.NewReader(body))
			if err != nil {
				return nil, fmt.Errorf("building request to %s: %w", url, err)
			}
			for k, v := range headersFor(key) {
				req.Header.Set(k, v)
			}
			resp, err := client.Do(req)
			if err != nil {
				lastErr = fmt.Errorf("request to %s failed (attempt %d/%d): %w", url, attempt+1, attempts, err)
				if ctx.Err() != nil {
					return nil, ctx.Err()
				}
				if attempt < attempts-1 && isRetryableTransportError(err) {
					if berr := sleepBackoff(ctx, backoffDelays[attempt]); berr != nil {
						return nil, berr
					}
					continue
				}
				return nil, lastErr
			}
			if isRotatingStatus(resp.StatusCode) && ki < len(order)-1 {
				pool.noteRotation(idx, order[ki+1], resp.StatusCode)
				resp.Body.Close()
				break
			}
			if isRetryableStatus(resp.StatusCode) && attempt < attempts-1 {
				lastErr = fmt.Errorf("request to %s returned retryable status %d", url, resp.StatusCode)
				delay := retryDelay(resp, attempt)
				resp.Body.Close()
				if berr := sleepBackoff(ctx, delay); berr != nil {
					return nil, berr
				}
				continue
			}
			if !isRotatingStatus(resp.StatusCode) {
				pool.markAccepted(idx)
			}
			// Wrap the body so every read — the stream scan and any
			// error-body read — aborts on a progress timeout.
			resp.Body = newProgressReader(resp.Body)
			return resp, nil
		}
	}
	if lastErr != nil {
		return nil, lastErr
	}
	return nil, fmt.Errorf("request to %s failed after %d attempts", url, attempts)
}

// estimateToolDefinitionTokens estimates the prompt cost of the
// tool definitions sent on a call: CountTokens over their JSON,
// the same basis the free-pool request-fit filter uses
// (estimateRequestTokens). Provider-neutral on purpose — each
// provider wraps definitions differently on the wire, and the
// wrapper framing is small next to the schemas themselves.
// Empty set costs 0, so no-tools estimates are unchanged. A
// marshal failure (unserialisable schema) degrades to 0 rather
// than failing the call: this is an estimate, never a gate.
func estimateToolDefinitionTokens(tools []ToolDefinition) int {
	if len(tools) == 0 {
		return 0
	}
	raw, err := json.Marshal(tools)
	if err != nil {
		return 0
	}
	return CountTokens(string(raw))
}

// estimateUsage fills in only the usage fields the provider left at
// zero, from a rough token estimate, and derives the total from the
// (possibly estimated) components. It stamps Usage.Source and
// Usage.EstimatedTokens (M-F10): provider-reported counts are the
// charged numbers, the heuristic is the documented fallback only. A reported non-zero split field is
// never overwritten: a provider that reports prompt tokens but no
// total keeps its prompt count. The one exception is a total that
// cannot include the prompt the heuristic just filled (see the
// recompute below). Cache fields are normalised, never
// invented: a reported hit above the prompt is clamped to the
// prompt, and a missing miss is derived as prompt − hit — but only
// when the provider actually reported a cache split (CacheReported);
// an estimated prompt with no cache data stays unreported, so a
// fabricated estimate is never displayed as a measured 0 hits.
func estimateUsage(req ChatRequest, msg Message, reported Usage) Usage {
	// negusage609: negative reported counts are malformed, not
	// a measurement — clamp to unreported before zero-fill.
	reported = clampNegativeUsage609(reported)
	// hugecap620: a count above 10M (10x the largest context
	// window) is likewise malformed — unreported, never charged
	// verbatim or overflowed into a negative total.
	reported = clampHugeUsage620(reported)
	// Source + reconciliation (M-F10): the heuristic total is
	// always computed and kept on EstimatedTokens, but it only
	// FILLS counts the provider left at zero — provider-reported
	// numbers are charged verbatim, and Source says which
	// happened so budgets, the footer and the turn log never
	// present an estimate as a measurement.
	// The prompt the provider actually received includes the
	// tool definitions sent on this call (req.Tools — the
	// deferred set as sent, not the full catalogue). Counting
	// message contents only understated estimated turns by the
	// whole tool block (~3,874 tok/call for the core set,
	// docs/prompt-cache-discipline.md), so budget/footer/turn-log
	// numbers on estimated turns understated the wire cost.
	estPrompt := CountTokens(joinContents(req.Messages)) + estimateToolDefinitionTokens(req.Tools)
	// F30: reasoning tokens are completion tokens the provider
	// generated (and re-bills as prompt on the echo step).
	estCompletion := CountTokens(msg.Content) + CountTokens(msg.ReasoningContent)
	reported.EstimatedTokens = estPrompt + estCompletion
	// Source classification (P3): `mixed` only when heuristic
	// tokens actually fill a field. Two shapes estimated
	// nothing and stay provider: prompt+completion reported with
	// no total (the total is the arithmetic sum), and a split
	// whose total equals prompt+completion with a legitimately
	// zero side (Anthropic/Ollama construct total that way; a
	// zero output count is a report, not a gap to fill).
	// Asymmetric on purpose: a zero PROMPT is never a real
	// report (the request had tokens), so it stays a gap the
	// heuristic fills; a zero completion with total == prompt
	// is a real zero-output report.
	reportedSplit := reported.PromptTokens > 0 &&
		(reported.CompletionTokens > 0 || reported.TotalTokens == reported.PromptTokens)
	switch {
	case reportedSplit:
		reported.Source = UsageSourceProvider
	case reported.PromptTokens == 0 && reported.CompletionTokens == 0 && reported.TotalTokens == 0:
		reported.Source = UsageSourceEstimated
	default:
		filled := 0
		if reported.PromptTokens == 0 {
			filled += estPrompt
		}
		if reported.CompletionTokens == 0 {
			filled += estCompletion
		}
		if filled > 0 {
			reported.Source = UsageSourceMixed
		} else {
			reported.Source = UsageSourceProvider
		}
	}
	promptFilled := false
	reportedCompletion := reported.CompletionTokens
	if !reportedSplit {
		if reported.PromptTokens == 0 {
			reported.PromptTokens = estPrompt
			promptFilled = true
		}
		if reported.CompletionTokens == 0 {
			reported.CompletionTokens = estCompletion
		}
	}
	// Derive the total when none was reported — and recompute it
	// when the heuristic filled the prompt but the reported total
	// cannot already include one (total <= reported completion:
	// Anthropic/Ollama construct total = prompt + completion, so
	// a completion-only report arrives with total == completion).
	// Without the recompute, prompt+completion != total and
	// budget/footer, charging TotalTokens, never charge the
	// filled prompt (tool definitions included). A reported total
	// above the completion can include the prompt and stays
	// verbatim.
	if reported.TotalTokens == 0 || (promptFilled && reported.TotalTokens <= reportedCompletion) {
		reported.TotalTokens = reported.PromptTokens + reported.CompletionTokens
	}
	// totalfloor612: a positive reported total below the split is
	// malformed — floor it so the budget meter never charges less
	// than prompt+completion. A total above the split stays
	// verbatim for cost remainder pricing.
	reported = floorTotal612(reported)
	if reported.CacheReported {
		// F5: this call's whole prompt is covered by its split.
		reported.CacheCoveredPromptTokens = reported.PromptTokens
		if reported.PromptCacheHitTokens > reported.PromptTokens {
			reported.PromptCacheHitTokens = reported.PromptTokens
		}
		if reported.PromptCacheHitTokens < 0 {
			reported.PromptCacheHitTokens = 0
		}
		if reported.PromptCacheMissTokens == 0 && reported.PromptCacheHitTokens > 0 {
			reported.PromptCacheMissTokens = reported.PromptTokens - reported.PromptCacheHitTokens
		}
		if reported.PromptCacheMissTokens < 0 {
			reported.PromptCacheMissTokens = 0
		}
	}
	return reported
}

// apiError builds a descriptive error for a non-2xx response, including a
// capped excerpt of the body so provider error messages stay visible
// without flooding logs. It returns a typed *APIError so the failover
// classifier (ClassifyProviderError) can read the status without
// string matching; the Error text is the long-standing plain text,
// byte-identical, so logs and existing error assertions are unchanged.
func apiError(provider string, status int, body []byte) error {
	excerpt := strings.TrimSpace(string(body))
	if len(excerpt) > errBodyExcerpt {
		excerpt = excerpt[:errBodyExcerpt] + "..."
	}
	return &APIError{Provider: provider, Status: status, Body: excerpt}
}

// bodyExcerpt is a small helper for stream error paths.
func bodyExcerpt(body []byte) string {
	s := strings.TrimSpace(string(body))
	if len(s) > errBodyExcerpt {
		s = s[:errBodyExcerpt] + "..."
	}
	return s
}
