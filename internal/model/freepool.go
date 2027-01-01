// Package model — native free-pool router (M-H4).
//
// Orion's own replacement for the Orion Core orfree.py aggregator: when
// providers.openrouter.free_pool.enabled is set, the openrouter
// provider becomes a router over OpenRouter's live free pool
// instead of one pinned model. It discovers the pool from the
// catalog (GET {base_url}/models), keeps only models that are
// verifiably free, ranks them by learned health, and rotates on
// failure with cooldowns. The laptop aggregator is no longer in
// the path; the bot needs only its OpenRouter key.
//
// Never-paid guarantee (the hard rule): a model is attempted only
// if the most recent catalog snapshot lists it exactly once with
// prompt AND completion pricing exactly 0 (exact decimal-string
// zero), no non-zero add-on pricing (web_search, cache, request,
// image, ...), no non-string pricing value (a pricing.overrides
// tier or a numeric discount disqualifies that model), and no
// non-zero top_provider.pricing. Dynamic (-1), missing,
// duplicated or unparseable pricing excludes the model; one
// malformed catalog entry never kills discovery for the rest.
// The pinned providers.openrouter.model is NOT a fallback: an
// empty pool, a failed discovery with no usable snapshot, or an
// exhausted pool is an honest error, never a silent paid call —
// and pool-originated errors classify FailoverNone (see
// freePoolError) — internal catalog/chat/stream deadlines
// included, when the caller's context is still alive — so the
// provider fallback chain cannot continue the turn on another,
// paid provider either. While the pool is enabled the turn
// either runs on a catalog-verified free model or fails. A
// snapshot older than freePoolMaxStale is refused
// for the same reason — pricing that old cannot prove a model
// is still free.
//
// Beyond Orion Core's static cascade (tool-capable first, largest
// context, fixed cooldown): ranking is learned per model from
// request success, structural tool-call validity and latency EWMA
// with a neutral prior, so unseen models are explored after
// proven ones and proven-bad ones sink. Cooldowns escalate on
// consecutive failures and carry jitter. Attempts are bounded
// (max_attempts distinct models, one try each — the router owns
// rotation, so per-model providers run with internal retries
// off), discovery is single-flight with a failure retry interval,
// and auth failures abort immediately (a bad key is not a model
// problem, and records nothing against the model's health).
// Rotation inside one attempt may try each configured key, so
// total HTTP requests per call are hard-capped
// (freePoolMaxRequestsPerCall, catalog fetch included) instead
// of multiplying max_attempts by the key count.
//
// State (snapshot, health, stats) is shared package-wide per
// endpoint+credential fingerprint, like the context-window probe
// cache: the daemon default, per-chat rebuilds and fallback legs
// all learn from the same table instead of fragmenting it.
// Per-model stats surface in /usage via FreePoolUsageLines.
package model

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"math/rand"
	"net/http"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// FreePoolModelName is the virtual model id the router reports
// (ModelName, footer fallback, cost bucket when a response names
// no serving model). The concrete serving model rides on
// ChatResponse.ServingModel, exactly as with the aggregator.
const FreePoolModelName = "free-pool"

const (
	// freePoolMinContextTokens is the pool floor: a model whose
	// effective window is below this cannot hold the agent's
	// system prompt + tools + history budget (half the window),
	// so it is excluded even when free and tool-capable.
	freePoolMinContextTokens = 65536
	// freePoolMaxStale bounds how old a catalog snapshot may be
	// when refresh keeps failing. Past it the router refuses to
	// attempt anything: stale pricing cannot prove free.
	freePoolMaxStale = time.Hour
	// freePoolRetryInterval is the negative-cache interval after
	// a failed discovery, so a catalog outage cannot turn every
	// turn into a catalog hammering (rate-limit storm bound).
	freePoolRetryInterval = 30 * time.Second
	// freePoolMaxCooldown caps escalated cooldowns.
	freePoolMaxCooldown = time.Hour
	// freePoolMaxTrackedStats caps the learned-stats table;
	// models that left the pool are pruned oldest-first past it.
	freePoolMaxTrackedStats = 512
	// freePoolUsageMaxModels caps /usage per-model lines.
	freePoolUsageMaxModels = 8
	// freePoolMaxRequestsPerCall hard-caps total HTTP requests
	// (catalog fetch + chat/stream attempts, credential
	// rotations included) for one Chat/Stream call. Without it
	// the attempt bound multiplies by the key count:
	// max_attempts models x N keys each on 401/403/429.
	freePoolMaxRequestsPerCall = 32
	// freePoolRegistryIdleTTL bounds how long a registry entry
	// may sit untouched (no build, no Chat/Stream use) before
	// the next build's lazy prune evicts it (per-chat S6,
	// F-05b). A day-stale learning state is worthless, so
	// losing its /usage stats is intended hygiene.
	freePoolRegistryIdleTTL = 24 * time.Hour
	// freePoolRegistryMaxEntries hard-caps registry entries;
	// past it the prune evicts oldest-idle first. Rotation
	// adds entries rarely, so 64 is far above practice.
	freePoolRegistryMaxEntries = 64
)

// freePoolDiscoveryTimeout bounds one catalog fetch. A var (like
// the provider timeout vars) so tests can prove the internal-
// deadline path without waiting out the production value.
var freePoolDiscoveryTimeout = 15 * time.Second

// freePoolError marks an error as pool-originated.
// ClassifyProviderError returns FailoverNone for it (checked
// before the wrapped error's own class): while the free pool
// is enabled a pool failure must never fail the turn over to
// another provider, because that provider may be paid — the
// never-paid guarantee covers the whole turn, not just the
// openrouter leg.
type freePoolError struct{ err error }

func (e *freePoolError) Error() string { return e.err.Error() }
func (e *freePoolError) Unwrap() error { return e.err }

// poolError wraps err as pool-originated (idempotent). A
// context error passes through bare ONLY when the caller's own
// ctx is done — a cancelled turn is not a pool failure and the
// fallback chain already refuses to fail over on a dead ctx.
// An internal deadline (catalog discovery timeout, chat/stream
// totalTimeout) firing while the caller ctx is alive is a pool
// failure like any other: wrapped, so it classifies
// FailoverNone instead of transient and the turn cannot
// continue on a paid provider.
func poolError(ctx context.Context, err error) error {
	if err == nil {
		return nil
	}
	if ctx != nil && ctx.Err() != nil &&
		(errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)) {
		return err
	}
	var pe *freePoolError
	if errors.As(err, &pe) {
		return err
	}
	return &freePoolError{err: err}
}

// errFreePoolRequestBudget is returned by the budget transport
// when a call's request cap is spent.
var errFreePoolRequestBudget = errors.New("openrouter free pool: per-call request budget exhausted")

// freePoolBudgetTransport counts HTTP requests for one call and
// refuses past freePoolMaxRequestsPerCall, so credential
// rotation cannot multiply the attempt bound by the key count.
type freePoolBudgetTransport struct {
	base      http.RoundTripper
	remaining atomic.Int32
}

func (t *freePoolBudgetTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if t.remaining.Add(-1) < 0 {
		return nil, errFreePoolRequestBudget
	}
	return t.base.RoundTrip(req)
}

// budgetedClient clones the provider client with a fresh
// per-call request budget.
func (p *freePoolProvider) budgetedClient() *http.Client {
	c := *p.client
	base := c.Transport
	if base == nil {
		base = http.DefaultTransport
	}
	bt := &freePoolBudgetTransport{base: base}
	bt.remaining.Store(freePoolMaxRequestsPerCall)
	c.Transport = bt
	return &c
}

// freePoolModel is one catalog-verified free model.
type freePoolModel struct {
	ID            string
	ContextTokens int // effective window (top_provider when lower)
	ToolCapable   bool
	VisionCapable bool
}

// FreePoolCache tracks prompt volume for one catalog model. Total includes
// estimates. Only covered prompt tokens contribute to the cache hit rate.
type FreePoolCache struct {
	PromptTokens  int64
	CoveredTokens int64
	HitTokens     int64
}

// freePoolModelStat is the learned health record for one model.
// The exported copy is FreePoolModelStat.
type freePoolModelStat struct {
	Attempts          int
	Successes         int
	Failures          int
	ToolAttempts      int
	ToolSuccesses     int
	ToolCallResponses int
	Cache             FreePoolCache
	LatencyEWMAms     float64
	ConsecutiveFails  int
	CooldownUntil     time.Time
	LastErrorClass    string
	LastSeen          time.Time
}

// FreePoolModelStat is one model's pool record, for /usage and
// diagnostics. Counts are since daemon start (in-memory learning;
// nothing is persisted).
type FreePoolModelStat struct {
	Model             string
	InPool            bool // in the latest catalog snapshot
	ToolCapable       bool
	ContextTokens     int
	Attempts          int
	Successes         int
	Failures          int
	ToolAttempts      int
	ToolSuccesses     int
	ToolCallResponses int
	Cache             FreePoolCache
	LatencyEWMAms     float64
	CooldownUntil     time.Time
	LastErrorClass    string
}

// freePoolState is the shared per-endpoint router state.
type freePoolState struct {
	mu         sync.Mutex
	refreshMu  sync.Mutex // single-flight discovery
	snapshot   []freePoolModel
	fetchedAt  time.Time // last successful discovery
	lastTry    time.Time // last discovery attempt (success or failure)
	lastErr    error
	stats      map[string]*freePoolModelStat
	discovered bool // at least one successful discovery
	// lastUsed is the Unix-nano stamp of the last build or
	// Chat/Stream use, driving registry eviction (per-chat S6,
	// F-05b). Atomic, never under mu: the prune reads it under
	// freePoolRegistryMu and must not take state.mu there
	// (FreePoolUsageLines releases the registry lock before
	// state.mu; inverting that order would deadlock).
	lastUsed atomic.Int64
}

// touch records a build or use of the state at now.
func (s *freePoolState) touch(now time.Time) {
	s.lastUsed.Store(now.UnixNano())
}

var (
	freePoolRegistryMu sync.Mutex
	freePoolRegistry   = map[string]*freePoolState{}
)

// freePoolStateFor returns the shared state for an endpoint +
// credential pool, touched at now. The key carries a hash of
// the keys, never a key itself.
//
// It also runs the registry's lazy prune under
// freePoolRegistryMu (per-chat S6, F-05b; no goroutine, the
// model package owns the lifecycle): entries idle more than
// freePoolRegistryIdleTTL are evicted, then oldest-idle entries
// beyond freePoolRegistryMaxEntries. The entry being returned
// is never evicted. Evicting an entry a live provider still
// holds is safe — the provider keeps recording into its state
// pointer; only /usage stops listing it and the next build for
// that pool relearns fresh.
func freePoolStateFor(cfg ProviderConfig, now time.Time) *freePoolState {
	h := sha256.Sum256([]byte(strings.Join(cfg.Keys(), "\x00")))
	key := contextWindowCacheKey(cfg.BaseURL) + "|" + hex.EncodeToString(h[:8])
	freePoolRegistryMu.Lock()
	defer freePoolRegistryMu.Unlock()
	st, ok := freePoolRegistry[key]
	if !ok {
		st = &freePoolState{stats: map[string]*freePoolModelStat{}}
		freePoolRegistry[key] = st
	}
	st.touch(now)
	pruneFreePoolRegistryLocked(key, now)
	return st
}

// pruneFreePoolRegistryLocked evicts idle and over-cap entries.
// Callers hold freePoolRegistryMu; keepKey (the entry being
// returned) is never evicted. Reads only the atomic lastUsed
// stamps — never state.mu (lock order, see freePoolState).
func pruneFreePoolRegistryLocked(keepKey string, now time.Time) {
	cutoff := now.Add(-freePoolRegistryIdleTTL).UnixNano()
	for k, st := range freePoolRegistry {
		if k != keepKey && st.lastUsed.Load() < cutoff {
			delete(freePoolRegistry, k)
		}
	}
	for len(freePoolRegistry) > freePoolRegistryMaxEntries {
		oldestKey := ""
		var oldest int64
		for k, st := range freePoolRegistry {
			if k == keepKey {
				continue
			}
			if lu := st.lastUsed.Load(); oldestKey == "" || lu < oldest {
				oldestKey, oldest = k, lu
			}
		}
		if oldestKey == "" {
			return // only the kept entry remains
		}
		delete(freePoolRegistry, oldestKey)
	}
}

// freePoolProvider is the router. One instance per provider build;
// the learning state behind it is shared (see package comment).
type freePoolProvider struct {
	cfg          ProviderConfig
	client       *http.Client
	pool         *credentialPool
	state        *freePoolState
	maxAttempts  int
	refresh      time.Duration
	cooldown     time.Duration
	requireTools bool
	now          func() time.Time
	jitter       func() float64 // [0,1); tests pin it to 0
}

func newFreePoolProvider(cfg ProviderConfig, client *http.Client) (*freePoolProvider, error) {
	if err := ValidateFreePool(cfg.Name, cfg.FreePool); err != nil {
		return nil, err
	}
	fp := cfg.FreePool
	// 0 = try every ranked model (Irfan 2027-01-01, no
	// provider-limit stop); an explicit max_attempts is the
	// owner's own bound and is respected.
	maxAttempts := fp.MaxAttempts
	refresh := time.Duration(fp.RefreshSeconds) * time.Second
	if refresh == 0 {
		refresh = FreePoolDefaultRefreshSeconds * time.Second
	}
	cooldown := time.Duration(fp.CooldownSeconds) * time.Second
	if cooldown == 0 {
		cooldown = FreePoolDefaultCooldownSeconds * time.Second
	}
	requireTools := fp.RequireTools == nil || *fp.RequireTools
	if client == nil {
		client = sharedHTTPClient
	}
	return &freePoolProvider{
		cfg: cfg, client: client,
		pool:         newCredentialPool("openrouter", cfg),
		state:        freePoolStateFor(cfg, time.Now()),
		maxAttempts:  maxAttempts,
		refresh:      refresh,
		cooldown:     cooldown,
		requireTools: requireTools,
		now:          time.Now,
		jitter:       rand.Float64,
	}, nil
}

// Name reports "openrouter": cost buckets, the fallback chain and
// the footer keep naming the real provider; the concrete model
// rides on ServingModel.
func (p *freePoolProvider) Name() string { return "openrouter" }

// ModelName reports the virtual pool id.
func (p *freePoolProvider) ModelName() string { return FreePoolModelName }

// ContextWindow returns the smallest eligible pool window once
// discovered — any model the router may pick must fit the history
// budget derived from this — and the conservative OpenRouter
// fallback before discovery.
func (p *freePoolProvider) ContextWindow() int {
	p.state.mu.Lock()
	defer p.state.mu.Unlock()
	best := 0
	for _, m := range p.state.snapshot {
		if p.requireTools && !m.ToolCapable {
			continue
		}
		if m.ContextTokens < freePoolMinContextTokens {
			continue
		}
		if best == 0 || m.ContextTokens < best {
			best = m.ContextTokens
		}
	}
	if best == 0 {
		return openRouterUnknownModelWindow
	}
	return best
}

// WarmFreePool runs discovery now (daemon startup) so the first
// turn does not pay the catalog fetch and ContextWindow is real
// from the start. It returns the eligible pool size. A non-router
// provider reports (0, nil). Failure is the caller's to log, never
// fatal: the first turn retries discovery under the same bounds.
func WarmFreePool(ctx context.Context, p Provider) (int, error) {
	rp, ok := p.(*freePoolProvider)
	if !ok {
		return 0, nil
	}
	models, err := rp.discover(ctx, rp.budgetedClient())
	if err != nil {
		return 0, poolError(ctx, err)
	}
	n := 0
	for _, m := range models {
		if rp.eligible(m, false, 0) {
			n++
		}
	}
	return n, nil
}

// discover returns the current free-model snapshot, refreshing it
// when the TTL expired. Single-flight; failed refreshes serve the
// stale snapshot inside freePoolMaxStale and error beyond it (or
// with no snapshot at all).
func (p *freePoolProvider) discover(ctx context.Context, client *http.Client) ([]freePoolModel, error) {
	now := p.now()
	p.state.mu.Lock()
	if p.state.discovered && now.Sub(p.state.fetchedAt) < p.refresh {
		snap := p.state.snapshot
		p.state.mu.Unlock()
		return snap, nil
	}
	p.state.mu.Unlock()

	p.state.refreshMu.Lock()
	defer p.state.refreshMu.Unlock()
	now = p.now()
	p.state.mu.Lock()
	if p.state.discovered && now.Sub(p.state.fetchedAt) < p.refresh {
		snap := p.state.snapshot
		p.state.mu.Unlock()
		return snap, nil
	}
	// Negative cache: a just-failed discovery is not retried on
	// every turn. Serve stale inside the grace bound, else fail
	// with the recorded error.
	if !p.state.lastTry.IsZero() && now.Sub(p.state.lastTry) < freePoolRetryInterval && p.state.lastErr != nil {
		snap, fetchedAt, discovered, lastErr := p.state.snapshot, p.state.fetchedAt, p.state.discovered, p.state.lastErr
		p.state.mu.Unlock()
		if discovered && now.Sub(fetchedAt) <= freePoolMaxStale {
			return snap, nil
		}
		return nil, lastErr
	}
	p.state.mu.Unlock()

	models, err := p.fetchCatalog(ctx, client)
	now = p.now()
	p.state.mu.Lock()
	defer p.state.mu.Unlock()
	p.state.lastTry = now
	if err != nil {
		if ctx.Err() != nil {
			// Caller cancellation is not a catalog failure: do
			// not negative-cache it against the next turn.
			p.state.lastTry = time.Time{}
			return nil, ctx.Err()
		}
		p.state.lastErr = err
		if p.state.discovered && now.Sub(p.state.fetchedAt) <= freePoolMaxStale {
			return p.state.snapshot, nil
		}
		return nil, err
	}
	p.state.snapshot = models
	p.state.fetchedAt = now
	p.state.discovered = true
	p.state.lastErr = nil
	p.state.pruneStatsLocked(models)
	return models, nil
}

// fetchCatalog GETs {base_url}/models and filters it to
// verifiably-free models. Credentials rotate on auth/rate-limit
// rejection exactly as chat attempts do (one try per key): a
// revoked first key must not empty the pool when a later key
// works. A key is always sent when configured — a keyless
// catalog response may omit pricing, which would empty the pool.
func (p *freePoolProvider) fetchCatalog(ctx context.Context, client *http.Client) ([]freePoolModel, error) {
	url := strings.TrimSuffix(p.cfg.BaseURL, "/") + "/models"
	fetchCtx, cancel := context.WithTimeout(ctx, freePoolDiscoveryTimeout)
	defer cancel()
	order := p.pool.order()
	for ki, idx := range order {
		req, err := http.NewRequestWithContext(fetchCtx, http.MethodGet, url, nil)
		if err != nil {
			return nil, fmt.Errorf("openrouter free pool: building catalog request: %w", err)
		}
		req.Header.Set("Accept", "application/json")
		if key := p.pool.keyAt(idx); strings.TrimSpace(key) != "" {
			req.Header.Set("Authorization", "Bearer "+key)
		}
		resp, err := client.Do(req)
		if err != nil {
			return nil, fmt.Errorf("openrouter free pool: fetching model catalog: %w", err)
		}
		body, err := io.ReadAll(io.LimitReader(resp.Body, maxModelsResponseBytes+1))
		resp.Body.Close()
		if err != nil {
			return nil, fmt.Errorf("openrouter free pool: reading model catalog: %w", err)
		}
		if len(body) > maxModelsResponseBytes {
			return nil, fmt.Errorf("openrouter free pool: model catalog exceeds %d bytes", maxModelsResponseBytes)
		}
		if isRotatingStatus(resp.StatusCode) && ki < len(order)-1 {
			p.pool.noteRotation(idx, order[ki+1], resp.StatusCode)
			continue
		}
		if !isRotatingStatus(resp.StatusCode) {
			p.pool.markAccepted(idx)
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return nil, apiError("openrouter free pool catalog", resp.StatusCode, body)
		}
		return parseFreePoolCatalog(body)
	}
	return nil, fmt.Errorf("openrouter free pool: fetching model catalog: no credential accepted")
}

// parseFreePoolCatalog filters a catalog body to verifiably-free
// models. Each entry decodes independently: one malformed or
// oddly-shaped model (live catalogs carry pricing.overrides
// arrays, numeric pricing.discount, ...) disqualifies only
// itself, never the whole catalog. Pricing arrives as per-token
// decimal strings; a model qualifies only when it is listed
// exactly once (a duplicated id is ambiguous — free in one
// entry, paid in another — and is excluded), prompt and
// completion both parse to exactly 0, every other pricing field
// present is a string parsing to exactly 0 (a non-string value
// such as an overrides tier is a bill we cannot prove is $0),
// and top_provider.pricing carries no non-zero rate.
// Missing/unparseable/negative/non-finite pricing excludes the
// model — unknown is never free.
func parseFreePoolCatalog(body []byte) ([]freePoolModel, error) {
	var catalog struct {
		Data []json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(body, &catalog); err != nil {
		return nil, fmt.Errorf("openrouter free pool: decoding model catalog: %w", err)
	}
	type entry struct {
		ID            string                     `json:"id"`
		ContextLength int                        `json:"context_length"`
		Pricing       map[string]json.RawMessage `json:"pricing"`
		Supported     []string                   `json:"supported_parameters"`
		Architecture  struct {
			InputModalities []string `json:"input_modalities"`
		} `json:"architecture"`
		TopProvider struct {
			ContextLength int             `json:"context_length"`
			Pricing       json.RawMessage `json:"pricing"`
		} `json:"top_provider"`
	}
	// Duplicate counting is an id-only pre-pass over the raw
	// entries, BEFORE the full decode: a duplicate listing that
	// is malformed in a typed field (string context_length,
	// non-array supported_parameters) still makes its id
	// ambiguous and must exclude it — counting only successfully
	// decoded entries would let the well-formed twin through.
	counts := map[string]int{}
	for _, raw := range catalog.Data {
		var idOnly struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal(raw, &idOnly); err != nil {
			continue
		}
		if id := strings.TrimSpace(idOnly.ID); id != "" {
			counts[id]++
		}
	}
	var entries []entry
	for _, raw := range catalog.Data {
		var m entry
		if err := json.Unmarshal(raw, &m); err != nil {
			continue // one bad entry never kills discovery
		}
		id := strings.TrimSpace(m.ID)
		if id == "" {
			continue
		}
		m.ID = id
		entries = append(entries, m)
	}
	var out []freePoolModel
	for _, m := range entries {
		if counts[m.ID] > 1 || !pricingIsFree(m.Pricing) || !topProviderPricingIsFree(m.TopProvider.Pricing) {
			continue
		}
		ctxLen := m.ContextLength
		if m.TopProvider.ContextLength > 0 && (ctxLen == 0 || m.TopProvider.ContextLength < ctxLen) {
			ctxLen = m.TopProvider.ContextLength
		}
		fm := freePoolModel{ID: m.ID, ContextTokens: ctxLen}
		for _, param := range m.Supported {
			if param == "tools" {
				fm.ToolCapable = true
			}
		}
		for _, mod := range m.Architecture.InputModalities {
			if mod == "image" {
				fm.VisionCapable = true
			}
		}
		out = append(out, fm)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

// pricingIsFree reports whether a pricing map proves $0: prompt
// and completion present and exactly zero, and every field a
// string parsing to exactly zero. A non-string value (array,
// number, object, bool, null) disqualifies the model: its shape
// is a pricing tier we cannot prove free.
func pricingIsFree(pricing map[string]json.RawMessage) bool {
	if len(pricing) == 0 {
		return false
	}
	for _, field := range []string{"prompt", "completion"} {
		v, ok := pricing[field]
		if !ok || !rawPriceIsZero(v) {
			return false
		}
	}
	for _, v := range pricing {
		if !rawPriceIsZero(v) {
			return false
		}
	}
	return true
}

// rawPriceIsZero reports whether a raw JSON pricing value is a
// string holding exact decimal zero.
func rawPriceIsZero(raw json.RawMessage) bool {
	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		return false
	}
	return priceIsZero(s)
}

// topProviderPricingIsFree reports whether top_provider.pricing
// proves no charge: absent/null is fine; an object is fine only
// when every value is a zero string; a bare zero string/number
// is fine. Anything else (non-zero rate, numeric discount,
// array, bool) excludes the model — the serving provider's own
// pricing outranks the catalog headline.
func topProviderPricingIsFree(raw json.RawMessage) bool {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return true
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err == nil {
		for _, v := range obj {
			if !rawPriceIsZero(v) {
				return false
			}
		}
		return true
	}
	if rawPriceIsZero(raw) {
		return true
	}
	// Bare JSON number: exact decimal zero only.
	return priceIsZero(trimmed)
}

// priceIsZero reports whether s is exact decimal-string zero:
// optional sign, digits with an optional fraction and exponent,
// every mantissa digit 0. Deliberately NOT ParseFloat — a tiny
// nonzero price like 1e-400 underflows float64 to 0 but is
// still a price, and hex/underscore/NaN forms are not prices.
func priceIsZero(s string) bool {
	s = strings.TrimSpace(s)
	i := 0
	if i < len(s) && (s[i] == '+' || s[i] == '-') {
		i++
	}
	digits, nonzero := 0, false
	scan := func() {
		for i < len(s) && s[i] >= '0' && s[i] <= '9' {
			if s[i] != '0' {
				nonzero = true
			}
			digits++
			i++
		}
	}
	scan()
	if i < len(s) && s[i] == '.' {
		i++
		scan()
	}
	if digits == 0 {
		return false
	}
	if i < len(s) && (s[i] == 'e' || s[i] == 'E') {
		i++
		if i < len(s) && (s[i] == '+' || s[i] == '-') {
			i++
		}
		expDigits := 0
		for i < len(s) && s[i] >= '0' && s[i] <= '9' {
			expDigits++
			i++
		}
		if expDigits == 0 {
			return false
		}
	}
	return i == len(s) && !nonzero
}

// eligible applies the static pool filters: tool capability (when
// required), vision (when the request carries images), the
// context floor, and request fit.
func (p *freePoolProvider) eligible(m freePoolModel, needVision bool, estTokens int) bool {
	if p.requireTools && !m.ToolCapable {
		return false
	}
	if needVision && !m.VisionCapable {
		return false
	}
	if m.ContextTokens < freePoolMinContextTokens {
		return false
	}
	if estTokens > 0 && m.ContextTokens < estTokens {
		return false
	}
	return true
}

// estimateRequestTokens approximates the prompt size for the
// request-fit filter: message text, tool schemas, image tokens,
// plus an output reserve. Conservative is fine — it only skips
// models that cannot hold the turn.
func estimateRequestTokens(req ChatRequest) int {
	n := CountTokens(joinContents(req.Messages)) + estimateToolDefinitionTokens(req.Tools)
	for _, m := range req.Messages {
		n += len(m.Images) * EstimatedTokensPerImage
	}
	reserve := req.MaxTokens
	if reserve < 2048 {
		reserve = 2048
	}
	return n + reserve
}

func requestNeedsVision(req ChatRequest) bool {
	for _, m := range req.Messages {
		if len(m.Images) > 0 {
			return true
		}
	}
	return false
}

// rankFreePoolModels orders eligible models by learned health,
// excluding cooled ones. Score: smoothed success rate (Beta(1,1)
// prior, unseen = 0.5), tool-turn success rate on tool turns, and
// a latency term from the EWMA (unseen = neutral). Tie-break:
// larger context, then id — deterministic, so behaviour is
// reproducible and testable.
func rankFreePoolModels(models []freePoolModel, stats map[string]*freePoolModelStat, toolTurn bool, now time.Time) []freePoolModel {
	type scored struct {
		m     freePoolModel
		score float64
	}
	var pool []scored
	for _, m := range models {
		st := stats[m.ID]
		if st != nil && now.Before(st.CooldownUntil) {
			continue
		}
		pool = append(pool, scored{m, freePoolScore(st, toolTurn)})
	}
	sort.Slice(pool, func(i, j int) bool {
		if pool[i].score != pool[j].score {
			return pool[i].score > pool[j].score
		}
		if pool[i].m.ContextTokens != pool[j].m.ContextTokens {
			return pool[i].m.ContextTokens > pool[j].m.ContextTokens
		}
		return pool[i].m.ID < pool[j].m.ID
	})
	out := make([]freePoolModel, len(pool))
	for i, s := range pool {
		out[i] = s.m
	}
	return out
}

func freePoolScore(st *freePoolModelStat, toolTurn bool) float64 {
	success := 0.5
	tool := 0.5
	latency := 0.5
	if st != nil {
		success = float64(st.Successes+1) / float64(st.Attempts+2)
		if st.ToolAttempts > 0 {
			tool = float64(st.ToolSuccesses+1) / float64(st.ToolAttempts+2)
		}
		if st.LatencyEWMAms > 0 {
			latency = 1 / (1 + st.LatencyEWMAms/10000)
		}
	}
	if toolTurn {
		return 0.45*success + 0.35*tool + 0.20*latency
	}
	return 0.70*success + 0.30*latency
}

// candidates discovers, filters and ranks for one request. All
// errors are pool-originated (poolError): empty, all-cooled and
// catalog failures alike classify FailoverNone, so the fallback
// chain never continues a pool turn on a paid provider.
func (p *freePoolProvider) candidates(ctx context.Context, req ChatRequest, client *http.Client) ([]freePoolModel, error) {
	models, err := p.discover(ctx, client)
	if err != nil {
		return nil, poolError(ctx, err)
	}
	needVision := requestNeedsVision(req)
	est := estimateRequestTokens(req)
	var eligible []freePoolModel
	for _, m := range models {
		if p.eligible(m, needVision, est) {
			eligible = append(eligible, m)
		}
	}
	if len(eligible) == 0 {
		return nil, poolError(ctx, fmt.Errorf("openrouter free pool: no eligible free model (catalog lists %d free model(s); require_tools=%v, vision=%v, estimated request %d tokens, context floor %d) — refusing to fall back to a paid model",
			len(models), p.requireTools, needVision, est, freePoolMinContextTokens))
	}
	p.state.mu.Lock()
	stats := make(map[string]*freePoolModelStat, len(p.state.stats))
	for id, st := range p.state.stats {
		cp := *st
		stats[id] = &cp
	}
	p.state.mu.Unlock()
	ranked := rankFreePoolModels(eligible, stats, len(req.Tools) > 0, p.now())
	if len(ranked) == 0 {
		return nil, poolError(ctx, fmt.Errorf("openrouter free pool: all %d eligible free model(s) are cooling down after failures: %w",
			len(eligible), &APIError{Provider: "openrouter", Status: http.StatusTooManyRequests, Body: "free pool exhausted (all models cooling down)"}))
	}
	// Reuse the last successful catalog ID within this turn. Preference
	// can only reorder already eligible, non-cooling free candidates.
	if req.PreferredFreeModel != "" {
		for i, m := range ranked {
			if m.ID == req.PreferredFreeModel {
				copy(ranked[1:i+1], ranked[:i])
				ranked[0] = m
				break
			}
		}
	}
	if p.maxAttempts > 0 && len(ranked) > p.maxAttempts {
		ranked = ranked[:p.maxAttempts]
	}
	return ranked, nil
}

// subProvider builds the per-model client for one attempt.
// Internal retries are OFF (attempts=1): the router owns rotation,
// so one attempt is one request per credential, never a same-model
// retry storm. The credential pool is shared, so key rotation and
// stickiness behave exactly as the pinned provider's.
func (p *freePoolProvider) subProvider(modelID string, client *http.Client) *openAIProvider {
	cfg := p.cfg
	cfg.Model = modelID
	cfg.FreePool = FreePoolConfig{}
	return &openAIProvider{name: "openrouter", cfg: cfg, client: client, pool: p.pool, attempts: 1}
}

func (p *freePoolProvider) statLocked(id string) *freePoolModelStat {
	st, ok := p.state.stats[id]
	if !ok {
		st = &freePoolModelStat{}
		p.state.stats[id] = st
	}
	return st
}

// validPoolCalls reports whether every call names a tool offered
// in this request and carries schema-valid arguments (JSON object,
// required fields present, declared property types matched). F4:
// anything less earns no tool credit — an invalid-args or no-call
// tool turn must not raise the model's tool score.
func validPoolCalls(tools []ToolDefinition, calls []ToolCall) bool {
	if len(calls) == 0 {
		return false
	}
	byName := make(map[string]ToolDefinition, len(tools))
	for _, td := range tools {
		byName[td.Name] = td
	}
	for _, c := range calls {
		td, ok := byName[c.Name]
		if !ok {
			return false
		}
		var args map[string]any
		if err := json.Unmarshal([]byte(c.Arguments), &args); err != nil || args == nil {
			return false
		}
		// In-process tools use []string. JSON-decoded tools use []any.
		// A malformed required list must not award the model tool credit.
		switch req := td.Parameters["required"].(type) {
		case nil:
		case []string:
			for _, name := range req {
				if _, present := args[name]; !present {
					return false
				}
			}
		case []any:
			for _, r := range req {
				name, ok := r.(string)
				if _, present := args[name]; !ok || !present {
					return false
				}
			}
		default:
			return false
		}
		if props, ok := td.Parameters["properties"].(map[string]any); ok {
			for name, spec := range props {
				v, present := args[name]
				if !present {
					continue
				}
				specMap, ok := spec.(map[string]any)
				if !ok {
					continue
				}
				typ, _ := specMap["type"].(string)
				if typ != "" && !poolArgTypeOK(typ, v) {
					return false
				}
			}
		}
	}
	return true
}

func poolArgTypeOK(typ string, v any) bool {
	switch typ {
	case "string":
		_, ok := v.(string)
		return ok
	case "boolean":
		_, ok := v.(bool)
		return ok
	case "number":
		_, ok := v.(float64)
		return ok
	case "integer":
		f, ok := v.(float64)
		return ok && f == float64(int64(f))
	case "object":
		_, ok := v.(map[string]any)
		return ok
	case "array":
		_, ok := v.([]any)
		return ok
	case "null":
		return v == nil
	}
	return true // unknown schema type: not this check's call
}

// Keep streaming and ordinary replies on the same scoring and affinity
// path. A malformed tool call should not lock a retry onto that model.
func (p *freePoolProvider) acceptResponse(id string, req ChatRequest, resp *ChatResponse, dur time.Duration) {
	calls := resp.Message.ToolCalls
	valid := validPoolCalls(req.Tools, calls)
	p.recordSuccess(id, len(req.Tools) > 0, valid, dur, resp.Usage)
	if len(calls) == 0 || valid {
		resp.PoolModelID = id
	}
	if resp.ServingModel == "" {
		resp.ServingModel = id
	}
}

func (p *freePoolProvider) recordSuccess(id string, toolTurn bool, toolValid bool, dur time.Duration, u Usage) {
	p.state.mu.Lock()
	defer p.state.mu.Unlock()
	st := p.statLocked(id)
	st.Attempts++
	st.Successes++
	// Update the counters with the outcome under the same lock. Missing
	// splits affect coverage only. Never convert an unknown hit into zero.
	if prompt := int64(u.PromptTokens); prompt > 0 && prompt <= math.MaxInt64-st.Cache.PromptTokens {
		st.Cache.PromptTokens += prompt
		if covered := u.CoveredPrompt(); covered > 0 && u.PromptCacheHitTokens >= 0 && u.PromptCacheHitTokens <= covered {
			st.Cache.CoveredTokens += int64(covered)
			st.Cache.HitTokens += int64(u.PromptCacheHitTokens)
		}
	}
	st.ConsecutiveFails = 0
	st.CooldownUntil = time.Time{}
	if toolTurn {
		st.ToolAttempts++
		if toolValid {
			st.ToolSuccesses++
		}
	}
	if toolValid {
		st.ToolCallResponses++
	}
	ms := float64(dur.Milliseconds())
	if st.LatencyEWMAms == 0 {
		st.LatencyEWMAms = ms
	} else {
		st.LatencyEWMAms = 0.7*st.LatencyEWMAms + 0.3*ms
	}
	st.LastSeen = p.now()
}

// recordFailure learns from a failed attempt and benches the
// model per its failover class. Auth records NOTHING: the key
// is at fault, not the model, so attempts/failures/escalation
// must not be polluted by a bad credential. Cooldowns escalate
// x2 per consecutive failure, capped, with ±20% jitter.
func (p *freePoolProvider) recordFailure(id string, class FailoverClass, dur time.Duration) {
	if class == FailoverAuth {
		return
	}
	p.state.mu.Lock()
	defer p.state.mu.Unlock()
	st := p.statLocked(id)
	st.Attempts++
	st.Failures++
	st.ConsecutiveFails++
	st.LastErrorClass = class.String()
	st.LastSeen = p.now()
	base := p.cooldown
	if class == FailoverTransient || class == FailoverNone {
		if base > time.Minute {
			base = time.Minute
		}
	}
	shift := st.ConsecutiveFails - 1
	if shift > 4 {
		shift = 4
	}
	d := base << shift
	if d > freePoolMaxCooldown {
		d = freePoolMaxCooldown
	}
	d = time.Duration(float64(d) * (0.8 + 0.4*p.jitter()))
	st.CooldownUntil = p.now().Add(d)
}

// pruneStatsLocked bounds the stats table under pool churn:
// records for models no longer in the catalog are dropped
// oldest-first past the cap. Caller holds state.mu.
func (p *freePoolState) pruneStatsLocked(snapshot []freePoolModel) {
	if len(p.stats) <= freePoolMaxTrackedStats {
		return
	}
	inPool := make(map[string]bool, len(snapshot))
	for _, m := range snapshot {
		inPool[m.ID] = true
	}
	type aged struct {
		id string
		at time.Time
	}
	var stale []aged
	for id, st := range p.stats {
		if !inPool[id] {
			stale = append(stale, aged{id, st.LastSeen})
		}
	}
	sort.Slice(stale, func(i, j int) bool { return stale[i].at.Before(stale[j].at) })
	for _, s := range stale {
		if len(p.stats) <= freePoolMaxTrackedStats {
			break
		}
		delete(p.stats, s.id)
	}
}

// Chat rotates across ranked free models until one answers, the
// attempt bound is hit, auth fails, or ctx ends.
func (p *freePoolProvider) Chat(ctx context.Context, req ChatRequest) (*ChatResponse, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	// Touch-on-use (per-chat S6): an actively serving provider
	// must not cross the registry idle line and be evicted by
	// an unrelated build's prune.
	p.state.touch(p.now())
	client := p.budgetedClient()
	ranked, err := p.candidates(ctx, req, client)
	if err != nil {
		return nil, err
	}
	var lastErr error
	for _, m := range ranked {
		start := p.now()
		resp, err := p.subProvider(m.ID, client).Chat(ctx, req)
		dur := p.now().Sub(start)
		if err == nil {
			p.acceptResponse(m.ID, req, resp, dur)
			return resp, nil
		}
		if ctx.Err() != nil {
			// Caller cancellation/interrupt: never punish the model.
			return nil, ctx.Err()
		}
		if errors.Is(err, errFreePoolRequestBudget) {
			return nil, poolError(ctx, fmt.Errorf("openrouter free pool: stopped after %d requests in one call (attempt bound x credential rotation cap): %w", freePoolMaxRequestsPerCall, err))
		}
		class := ClassifyProviderError(err)
		p.recordFailure(m.ID, class, dur)
		if class == FailoverAuth {
			return nil, poolError(ctx, err)
		}
		lastErr = err
	}
	return nil, poolError(ctx, fmt.Errorf("openrouter free pool: all %d attempted free model(s) failed (last: %w)", len(ranked), lastErr))
}

// Stream is Chat with the streaming boundary: rotation only
// before the first emitted chunk. An error after content flowed
// is returned as-is — rotating would duplicate output.
func (p *freePoolProvider) Stream(ctx context.Context, req ChatRequest, fn func(chunk string) error) (*ChatResponse, error) {
	if fn == nil {
		return nil, fmt.Errorf("openrouter: Stream requires a non-nil chunk callback")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	// Touch-on-use (per-chat S6): see Chat.
	p.state.touch(p.now())
	client := p.budgetedClient()
	ranked, err := p.candidates(ctx, req, client)
	if err != nil {
		return nil, err
	}
	var lastErr error
	for _, m := range ranked {
		emitted := 0
		var fnErr error
		wrapped := func(chunk string) error {
			emitted++
			if err := fn(chunk); err != nil {
				fnErr = err
				return err
			}
			return nil
		}
		start := p.now()
		resp, err := p.subProvider(m.ID, client).Stream(ctx, req, wrapped)
		dur := p.now().Sub(start)
		if err == nil {
			p.acceptResponse(m.ID, req, resp, dur)
			return resp, nil
		}
		if fnErr != nil {
			// The consumer rejected a chunk: not a model failure.
			return nil, fnErr
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if errors.Is(err, errFreePoolRequestBudget) && emitted == 0 {
			return nil, poolError(ctx, fmt.Errorf("openrouter free pool: stopped after %d requests in one call (attempt bound x credential rotation cap): %w", freePoolMaxRequestsPerCall, err))
		}
		class := ClassifyProviderError(err)
		p.recordFailure(m.ID, class, dur)
		if class == FailoverAuth || emitted > 0 {
			return nil, poolError(ctx, err)
		}
		lastErr = err
	}
	return nil, poolError(ctx, fmt.Errorf("openrouter free pool: all %d attempted free model(s) failed (last: %w)", len(ranked), lastErr))
}

// FreePoolStats returns the per-model records behind p when p is
// the free-pool router, sorted by attempts (desc) then id.
func FreePoolStats(p Provider) ([]FreePoolModelStat, bool) {
	rp, ok := p.(*freePoolProvider)
	if !ok {
		return nil, false
	}
	return rp.state.statsSnapshot(), true
}

func (s *freePoolState) statsSnapshot() []FreePoolModelStat {
	s.mu.Lock()
	defer s.mu.Unlock()
	pool := make(map[string]freePoolModel, len(s.snapshot))
	for _, m := range s.snapshot {
		pool[m.ID] = m
	}
	ids := map[string]bool{}
	for id := range pool {
		ids[id] = true
	}
	for id := range s.stats {
		ids[id] = true
	}
	out := make([]FreePoolModelStat, 0, len(ids))
	for id := range ids {
		rec := FreePoolModelStat{Model: id}
		if m, ok := pool[id]; ok {
			rec.InPool = true
			rec.ToolCapable = m.ToolCapable
			rec.ContextTokens = m.ContextTokens
		}
		if st, ok := s.stats[id]; ok {
			rec.Attempts = st.Attempts
			rec.Successes = st.Successes
			rec.Failures = st.Failures
			rec.ToolAttempts = st.ToolAttempts
			rec.ToolSuccesses = st.ToolSuccesses
			rec.ToolCallResponses = st.ToolCallResponses
			rec.Cache = st.Cache
			rec.LatencyEWMAms = st.LatencyEWMAms
			rec.CooldownUntil = st.CooldownUntil
			rec.LastErrorClass = st.LastErrorClass
		}
		out = append(out, rec)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Attempts != out[j].Attempts {
			return out[i].Attempts > out[j].Attempts
		}
		return out[i].Model < out[j].Model
	})
	return out
}

// ClearFreePoolRegistry drops every shared pool state (snapshot,
// health, stats). Called when the daemon switches away from the
// pool or persists a pin with the pool off, so /usage stops
// reporting a router that is no longer in force. A later pool
// build starts learning fresh.
func ClearFreePoolRegistry() {
	freePoolRegistryMu.Lock()
	defer freePoolRegistryMu.Unlock()
	freePoolRegistry = map[string]*freePoolState{}
}

// FreePoolUsageLines renders the /usage free-pool block for every
// live pool state (in practice one): pool size, then the most
// attempted models with success/tool rates, latency and cooldown
// state. Empty when no router has been built — /usage then renders
// exactly as before.
func FreePoolUsageLines() []string {
	freePoolRegistryMu.Lock()
	states := make([]*freePoolState, 0, len(freePoolRegistry))
	for _, st := range freePoolRegistry {
		states = append(states, st)
	}
	freePoolRegistryMu.Unlock()
	var lines []string
	now := time.Now()
	for _, st := range states {
		stats := st.statsSnapshot()
		st.mu.Lock()
		discovered, poolSize := st.discovered, len(st.snapshot)
		st.mu.Unlock()
		attempted := 0
		for _, rec := range stats {
			if rec.Attempts > 0 {
				attempted++
			}
		}
		if !discovered && attempted == 0 {
			continue
		}
		lines = append(lines, fmt.Sprintf("Free pool (openrouter native router, never paid): %d free model(s) discovered, %d attempted", poolSize, attempted))
		shown := 0
		for _, rec := range stats {
			if rec.Attempts == 0 || shown >= freePoolUsageMaxModels {
				continue
			}
			shown++
			line := fmt.Sprintf("  %s: %d/%d ok", rec.Model, rec.Successes, rec.Attempts)
			if rec.ToolAttempts > 0 {
				line += fmt.Sprintf(", valid tool responses %d/%d", rec.ToolSuccesses, rec.ToolAttempts)
			}
			if c := rec.Cache; c.CoveredTokens > 0 {
				line += fmt.Sprintf(", cache %.1f%% hit (%.1f%% coverage)",
					100*float64(c.HitTokens)/float64(c.CoveredTokens),
					100*float64(c.CoveredTokens)/float64(c.PromptTokens))
			} else if rec.Successes > 0 {
				line += ", cache unknown"
			}
			if rec.LatencyEWMAms > 0 {
				line += fmt.Sprintf(", ~%dms", int(rec.LatencyEWMAms))
			}
			if now.Before(rec.CooldownUntil) {
				line += fmt.Sprintf(", cooldown until %s UTC (%s)", rec.CooldownUntil.UTC().Format("15:04:05"), rec.LastErrorClass)
			}
			if !rec.InPool {
				line += ", left pool"
			}
			lines = append(lines, line)
		}
	}
	return lines
}
