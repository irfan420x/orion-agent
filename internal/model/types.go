// Package model defines the provider-neutral LLM interface for Orion.
// No provider is hardcoded in the core: providers are selected by config
// only, via ProviderConfig and NewProvider.
package model

import (
	"context"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Message is a single chat turn. ToolCalls is set on assistant messages
// that request tool execution; ToolCallID links a tool result back.
// Images carries image input on a message (vision): the raw bytes
// plus their MIME type. Tool results carry their images here (see
// internal/tools ToolResult); user messages carry them when a photo
// arrives with the turn. Images are sent only to providers whose
// model supports vision (see SupportsVision); other providers send
// the text Content only and never see the bytes. Images are never
// persisted with the message in memory — the agent records a
// text-only copy — so a base64 blob cannot bloat the message store.
type Message struct {
	Role       string         `json:"role"` // system, user, assistant, tool
	Content    string         `json:"content"`
	Images     []ImageContent `json:"images,omitempty"`
	ToolCalls  []ToolCall     `json:"tool_calls,omitempty"`
	ToolCallID string         `json:"tool_call_id,omitempty"`
	// ReasoningContent is provider-private reasoning text (the
	// wire field reasoning_content) returned with an assistant
	// tool-call message. Some adapters (DeepSeek thinking mode)
	// require it echoed back on the NEXT request of the same
	// turn or reject that request. It is transient by contract
	// (F30): json:"-" keeps it out of every persisted history,
	// transcript and log encoding, the agent records a stripped
	// copy, and only an adapter that requires the echo may put
	// it on the wire — never another provider, never a later
	// turn. ReasoningContentPresent distinguishes an explicitly
	// empty reasoning_content ("") the provider sent — which
	// must still be echoed as present — from no field at all.
	ReasoningContent        string `json:"-"`
	ReasoningContentPresent bool   `json:"-"`
}

// ImageContent is one image attached to a message. Data is the
// raw image bytes; MIMEType is the type sniffed from the bytes (see
// SniffImageMIME) — a declared type is never trusted.
type ImageContent struct {
	Data     []byte `json:"data,omitempty"`
	MIMEType string `json:"mime_type,omitempty"`
}

// SniffImageMIME reports the image type from the magic bytes, for
// the formats DeepSeek accepts (JPEG, PNG, GIF, WebP — detected
// from actual file content, not filename or declared MIME type, per
// DeepSeek's Vision guide). It returns "" for anything else: an
// unknown type must never be sent with a guessed MIME type.
func SniffImageMIME(data []byte) string {
	if len(data) >= 3 && data[0] == 0xFF && data[1] == 0xD8 && data[2] == 0xFF {
		return "image/jpeg"
	}
	if len(data) >= 8 && data[0] == 0x89 && data[1] == 'P' && data[2] == 'N' && data[3] == 'G' &&
		data[4] == 0x0D && data[5] == 0x0A && data[6] == 0x1A && data[7] == 0x0A {
		return "image/png"
	}
	if len(data) >= 6 && data[0] == 'G' && data[1] == 'I' && data[2] == 'F' && data[3] == '8' &&
		(data[4] == '7' || data[4] == '9') && data[5] == 'a' {
		return "image/gif"
	}
	if len(data) >= 12 && data[0] == 'R' && data[1] == 'I' && data[2] == 'F' && data[3] == 'F' &&
		data[8] == 'W' && data[9] == 'E' && data[10] == 'B' && data[11] == 'P' {
		return "image/webp"
	}
	return ""
}

// EstimatedTokensPerImage is the rough vision-token cost of one
// screenshot in a provider request (plan §7: ~1,000–1,700 for a
// 1280px screenshot on deepseek-flash). It is an estimate for the
// history budget only — never a billed count — and errs high so
// the request stays inside the window.
const EstimatedTokensPerImage = 1500

// ToolCall is one requested tool invocation.
type ToolCall struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Arguments string `json:"arguments"` // JSON object string
}

// ToolDefinition describes a tool to the model (OpenAI-style function schema).
type ToolDefinition struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	Parameters  map[string]any `json:"parameters"`
}

// ChatRequest is a single (non-streaming) completion request.
type ChatRequest struct {
	Messages  []Message        `json:"messages"`
	Tools     []ToolDefinition `json:"tools,omitempty"`
	MaxTokens int              `json:"max_tokens,omitempty"`
	// Temperature is a pointer so an explicit 0 (deterministic
	// sampling) can be sent: nil means "provider default", while
	// a pointer to 0.0 is sent as temperature 0.
	Temperature *float64 `json:"temperature,omitempty"`
	// StableTools is the number of leading Tools definitions
	// that are byte-stable across turns (M-H2): the core set.
	// Definitions after that boundary are the volatile tail —
	// tools revealed mid-session append there, so a reveal
	// changes the tail without moving the stable prefix. A
	// provider with explicit cache breakpoints (Anthropic)
	// places its tools breakpoint on the last stable tool;
	// automatic-cache providers ignore the field. The values
	// are distinct (fix round 1, F3): negative means
	// "unspecified" (the whole list is treated as stable),
	// zero means NO tool is stable (no tools breakpoint — the
	// safe zero value for a caller that never sets the field),
	// and a count beyond the list clamps to the whole list.
	// Callers sending tools with a stable core (the agent loop)
	// set the exact count.
	StableTools int `json:"-"`
	// Only eligible free candidates can satisfy this turn-local hint.
	PreferredFreeModel string `json:"-"`
}

// Usage reports token consumption when the provider supplies it.
//
// PromptCacheHitTokens / PromptCacheMissTokens are the provider's
// cache split of PromptTokens (DeepSeek: usage.prompt_cache_hit_tokens
// / prompt_cache_miss_tokens; OpenAI-compatible:
// usage.prompt_tokens_details.cached_tokens; Anthropic:
// usage.cache_read_input_tokens). CacheReported says the provider
// actually reported a cache split on this response: a zero hit count
// with CacheReported false means "unknown", never "no cache hit" —
// a provider that does not report caching (Ollama, or a stream
// whose usage chunk never arrived) must not be displayed as 0
// cached. Hit + miss normally sum to PromptTokens; when a provider
// reports only the hit side, the miss is derived (prompt − hit).
// Use CacheHit() / CacheMiss() to read the split: they clamp the
// hit into [0, PromptTokens] so a malformed provider report can
// never price more tokens as cached than the prompt contained.
type Usage struct {
	PromptTokens     int `json:"prompt_tokens"`
	CompletionTokens int `json:"completion_tokens"`
	TotalTokens      int `json:"total_tokens"`
	// PromptCacheHitTokens is the part of PromptTokens the
	// provider served from its prompt cache, billed at the
	// cache-hit rate (see internal/cost). Zero unless the
	// provider reported it — see CacheReported.
	PromptCacheHitTokens  int  `json:"prompt_cache_hit_tokens,omitempty"`
	PromptCacheMissTokens int  `json:"prompt_cache_miss_tokens,omitempty"`
	CacheReported         bool `json:"cache_reported,omitempty"`
	// CacheCoveredPromptTokens is the part of PromptTokens from
	// calls that reported a cache split — the honest denominator
	// for a cache-hit rate. Prompt from unreported calls is
	// unknown coverage, never a measured miss (F5).
	CacheCoveredPromptTokens int `json:"cache_covered_prompt_tokens,omitempty"`
	UnreportedPromptTokens   int `json:"unreported_prompt_tokens,omitempty"`
	// Source says where the counts came from (M-F10):
	// UsageSourceProvider when the provider reported them (the
	// numbers budgets charge), UsageSourceEstimated when it
	// reported none and the CountTokens heuristic filled them
	// (the documented fallback), UsageSourceMixed when only
	// some fields were reported. Empty on hand-built usages
	// that never passed a provider client.
	Source string `json:"source,omitempty"`
	// EstimatedTokens is the CountTokens heuristic total for
	// the same call, kept even when the provider reported real
	// counts so the turn log can reconcile provider vs
	// estimated (delta = reported - estimated). It is never
	// charged when Source is provider.
	EstimatedTokens int `json:"estimated_tokens,omitempty"`
}

// Usage sources (M-F10): provider-reported counts are what
// budgets charge; the heuristic is only the fallback for a
// provider that reports no usage.
const (
	UsageSourceProvider  = "provider"
	UsageSourceEstimated = "estimated"
	UsageSourceMixed     = "mixed"
)

// CombineUsageSource folds two usage sources into one: identical
// sources keep, empty yields to the other, anything else is
// mixed (part of the turn was measured, part estimated).
func CombineUsageSource(a, b string) string {
	if a == "" {
		return b
	}
	if b == "" || a == b {
		return a
	}
	return UsageSourceMixed
}

// CachePrompt is the prompt denominator with provider cache metadata.
// Single-call reports implicitly cover their prompt. Only mixed aggregates
// need to keep an explicit count of the unreported portion.
func (u Usage) CachePrompt() int {
	if !u.CacheReported {
		return 0
	}
	return max(0, u.PromptTokens-max(0, u.UnreportedPromptTokens))
}

func (u Usage) UnknownPrompt() int {
	return max(0, u.PromptTokens-u.CachePrompt())
}

// Add accumulates o into u: counts, cache split, estimated
// total and source. CacheReported sticks once any part reported
// a split. This is the one accumulation rule every meter (turn,
// per-provider bucket, side channel) shares, so no field can be
// silently dropped by one path and kept by another.
func (u *Usage) Add(o Usage) {
	if u.CacheReported || o.CacheReported {
		u.UnreportedPromptTokens = u.UnknownPrompt() + o.UnknownPrompt()
	}
	u.PromptTokens += o.PromptTokens
	u.CompletionTokens += o.CompletionTokens
	u.TotalTokens += o.TotalTokens
	u.PromptCacheHitTokens += o.PromptCacheHitTokens
	u.PromptCacheMissTokens += o.PromptCacheMissTokens
	if o.CacheReported {
		u.CacheReported = true
		u.CacheCoveredPromptTokens += o.CoveredPrompt()
	}
	u.EstimatedTokens += o.EstimatedTokens
	u.Source = CombineUsageSource(u.Source, o.Source)
}

// CoveredPrompt returns the prompt tokens covered by a reported
// cache split, clamped into [0, PromptTokens]. Zero means the
// rate is unknown — never a measured 0% hit (F5).
func (u Usage) CoveredPrompt() int {
	if !u.CacheReported || u.CacheCoveredPromptTokens < 0 {
		return 0
	}
	if u.CacheCoveredPromptTokens > u.PromptTokens {
		return u.PromptTokens
	}
	return u.CacheCoveredPromptTokens
}

// CacheHit returns the cache-hit prompt tokens, clamped into
// [0, PromptTokens]: a provider report of more cached tokens than
// prompt tokens is malformed input, never a larger discount.
func (u Usage) CacheHit() int {
	if u.PromptCacheHitTokens < 0 {
		return 0
	}
	if u.PromptCacheHitTokens > u.PromptTokens {
		return u.PromptTokens
	}
	return u.PromptCacheHitTokens
}

// CacheMiss returns the cache-miss prompt tokens, derived as
// prompt − hit (never negative), so pricing is always consistent
// with prompt = hit + miss. The provider's own miss number is
// kept on PromptCacheMissTokens for reporting; a disagreement
// between the two is a provider inconsistency, and the derived
// split is the one that is billed.
func (u Usage) CacheMiss() int {
	miss := u.PromptTokens - u.CacheHit()
	if miss < 0 {
		return 0
	}
	return miss
}

// ModelNameProvider is the OPTIONAL capability a provider
// implements when it can name the model it is configured for. It
// is optional (same pattern as ContextWindowProvider) so test
// fakes keep working: ModelName reports ok=false for them and
// callers fall back to the configured model name. The agent uses
// it to name the serving model after a failover, so a switched
// turn meters each leg under its own model.
type ModelNameProvider interface {
	// ModelName returns the model this provider is configured for.
	ModelName() string
}

// ModelName returns the configured model of p and true when p
// implements ModelNameProvider, or ("", false) when it does not.
func ModelName(p Provider) (string, bool) {
	if p == nil {
		return "", false
	}
	mn, ok := p.(ModelNameProvider)
	if !ok {
		return "", false
	}
	return mn.ModelName(), true
}

// ChatResponse is the model's reply.
type ChatResponse struct {
	Message      Message `json:"message"`
	FinishReason string  `json:"finish_reason"` // stop, tool_calls, length, error
	Usage        Usage   `json:"usage"`
	// ServingModel is the model id the provider reports actually
	// serving this response (the wire "model" field), when it
	// reports one. It differs from the configured model exactly
	// where selection happens server-side (M-F1: the or-free
	// aggregator's cascade, OpenRouter's openrouter/auto), so the
	// footer can name the real model instead of the virtual route.
	// Empty when the provider reports none — callers fall back to
	// the configured model, exactly as before.
	ServingModel string `json:"serving_model,omitempty"`
	// The ID selected from the free catalog can differ from the wire model.
	PoolModelID string `json:"-"`
}

// Provider is the interface every LLM provider must implement.
// Implementations must honour ctx cancellation/timeout, never retry
// indefinitely (max 3 attempts with backoff), and return descriptive
// errors when the API key or endpoint is missing/misconfigured.
type Provider interface {
	// Name returns the provider identifier, e.g. "openai", "anthropic", "ollama".
	Name() string
	// Chat performs one completion, possibly requesting tool calls.
	Chat(ctx context.Context, req ChatRequest) (*ChatResponse, error)
	// Stream performs one streaming completion and returns the full
	// response once the turn completes: the accumulated content, any
	// tool calls the model requested, usage, and the finish reason.
	// fn is called for each content chunk as it arrives, so callers
	// see the reply live; chunks are content only — tool calls are
	// delivered in the returned response, never as chunks. Exactly
	// one provider call backs each Stream invocation (a provider
	// whose stream yields nothing usable may fall back to a single
	// Chat internally and return that response instead). A provider
	// without native streaming may call Chat once and emit the full
	// content as a single chunk.
	Stream(ctx context.Context, req ChatRequest, fn func(chunk string) error) (*ChatResponse, error)
}

// ProviderConfig selects and configures one provider. It is the only
// provider configuration the core ever sees.
type ProviderConfig struct {
	Name string `json:"name"` // openai | deepseek | anthropic | ollama | openrouter | or-free | custom
	// APIKey is the primary credential; empty for local
	// providers. APIKeys holds additional credentials for the
	// same provider (P2-4): the pool is APIKey first, then
	// APIKeys in listed order, and an auth/rate-limit rejection
	// rotates to the next key (see credential_pool.go). Either
	// field alone is a complete configuration — a single-key
	// config behaves exactly as before.
	APIKey  string   `json:"api_key"`
	APIKeys []string `json:"api_keys,omitempty"`
	BaseURL string   `json:"base_url"` // override endpoint; empty = provider default
	Model   string   `json:"model"`
	// FreePool opts this provider into the native free-pool
	// router (M-H4). Only valid on openrouter; disabled (the
	// zero value) means the pinned Model is used exactly as
	// before. config.ProviderConfig mirrors this field.
	FreePool FreePoolConfig `json:"free_pool,omitempty"`
}

// FreePoolConfig configures the native OpenRouter free-pool
// router (M-H4, freepool.go): live discovery of 0/0-priced
// models, health-scored rotation, cooldowns, and a hard
// never-paid guarantee (only catalog-verified free models are
// ever attempted; the pinned Model is not a fallback, and
// pool failures never fail over to another provider). Zero
// numeric fields take the documented defaults; out-of-range
// values are rejected by NewProvider/config validation, never
// silently clamped.
type FreePoolConfig struct {
	// Enabled turns the router on. Default false: opt-in only.
	Enabled bool `json:"enabled,omitempty"`
	// MaxAttempts bounds how many distinct pool models one
	// Chat/Stream call may try. 0 = default 4; valid 1-8.
	// Credential rotation inside an attempt may add one
	// request per configured key, so the worst case is
	// MaxAttempts x keys (+ catalog fetches) — hard-capped at
	// 32 total HTTP requests per call (freepool.go).
	MaxAttempts int `json:"max_attempts,omitempty"`
	// RefreshSeconds is the catalog snapshot TTL. 0 = default
	// 600; valid 60-3600.
	RefreshSeconds int `json:"refresh_seconds,omitempty"`
	// CooldownSeconds is the base bench time after a
	// rate-limit/billing/not-found failure (transient failures
	// bench for min(this, 60s); consecutive failures escalate).
	// 0 = default 300; valid 10-3600.
	CooldownSeconds int `json:"cooldown_seconds,omitempty"`
	// RequireTools restricts the pool to models whose catalog
	// entry lists "tools" in supported_parameters. Nil (the
	// default) means true — the agent loop needs tool calls;
	// set false only to widen the pool for tool-less use.
	RequireTools *bool `json:"require_tools,omitempty"`
}

// FreePool defaults and bounds (M-H4). Shared by config
// validation and NewProvider so the two gates cannot disagree.
const (
	FreePoolDefaultMaxAttempts     = 4
	FreePoolMaxAttemptsLimit       = 8
	FreePoolDefaultRefreshSeconds  = 600
	FreePoolDefaultCooldownSeconds = 300
)

// ValidateFreePool checks bounds; name is the provider name for
// error messages. A disabled pool with stray numeric fields is
// still validated: a typo'd bound must fail loudly at load, not
// wait until the operator flips enabled.
func ValidateFreePool(name string, fp FreePoolConfig) error {
	if fp.MaxAttempts < 0 || fp.MaxAttempts > FreePoolMaxAttemptsLimit {
		return fmt.Errorf("free_pool.max_attempts for provider %q must be 0 (default %d) or 1-%d, got %d", name, FreePoolDefaultMaxAttempts, FreePoolMaxAttemptsLimit, fp.MaxAttempts)
	}
	if fp.RefreshSeconds != 0 && (fp.RefreshSeconds < 60 || fp.RefreshSeconds > 3600) {
		return fmt.Errorf("free_pool.refresh_seconds for provider %q must be 0 (default %d) or 60-3600, got %d", name, FreePoolDefaultRefreshSeconds, fp.RefreshSeconds)
	}
	if fp.CooldownSeconds != 0 && (fp.CooldownSeconds < 10 || fp.CooldownSeconds > 3600) {
		return fmt.Errorf("free_pool.cooldown_seconds for provider %q must be 0 (default %d) or 10-3600, got %d", name, FreePoolDefaultCooldownSeconds, fp.CooldownSeconds)
	}
	return nil
}

// Keys returns the provider's credential pool in rotation order:
// APIKey first, then APIKeys in listed order, each trimmed, with
// empty entries dropped and duplicates removed (a duplicated key
// would only waste an attempt on a credential already rejected).
// A keyless provider returns an empty slice. config.ProviderConfig
// mirrors this normalisation; keep the two in sync.
func (c ProviderConfig) Keys() []string {
	var keys []string
	seen := map[string]bool{}
	add := func(k string) {
		k = strings.TrimSpace(k)
		if k == "" || seen[k] {
			return
		}
		seen[k] = true
		keys = append(keys, k)
	}
	add(c.APIKey)
	for _, k := range c.APIKeys {
		add(k)
	}
	return keys
}

// CountTokens estimates how many tokens text costs a provider.
//
// It is a BPE-shaped estimate, calibrated against DeepSeek's real
// usage counts (live probes, 2026-11-13 — see the footer
// token-accounting investigation): the old runes/4 rule tracked
// English prose (0.9x) and Go code (1.0x) but undercounted the two
// content classes that actually blow the history budget — Bengali
// text (1.9x under: ~2 runes per token) and dense markup/URLs (2.3x
// under: a 96,929-rune RSS feed the model fetched cost 56,742 real
// prompt tokens, not 24,232). The budget in internal/core is enforced
// in these units, so an estimator that undercounts dense content by
// 2.3x lets a ~60k-token prompt through a 32,768-token budget —
// which is exactly the "59,635 tokens for a trivial question"
// footer the investigation reproduced.
//
// Rules, measured against DeepSeek (real counts in brackets):
//
//   - Whitespace costs nothing.
//   - A run of letters/digits is one word when short (<= 12 runes):
//     one token. English words and identifiers tokenize this way
//     ("hello world, this is a test" = 7 [real ~7]).
//   - A long varied run (> 12 runes, e.g. a URL or base64 article
//     ID) costs ~2 tokens per 3 runes: a 1,652-rune base64 run costs
//     1,176 real tokens [measured], a 1,694-rune URL 1,188 [measured].
//   - A repetitive run (at most 2 distinct runes, e.g. "xxxx…")
//     costs runes/4: BPE merges repeats efficiently ("a" x 40 costs
//     4 real tokens; the estimate says 10 — conservative).
//   - Every other rune — punctuation, symbols, combining marks —
//     costs one token: XML tags, JSON punctuation and Bengali vowel
//     signs each tokenize near one-per-rune.
//
// The estimate is deliberately conservative (it overcounts Bengali
// ~1.5x and never undercounts the measured dense samples: prose
// 1.03x, code 1.06x, Bengali 1.54x, RSS feed 1.06x of real). For a
// budget estimator that is the safe direction: overcounting trims
// history a little early, undercounting blows the context window and
// the bill. Counts are in runes, never bytes, so non-ASCII text is
// not inflated by its UTF-8 length.
func CountTokens(text string) int {
	if len(text) == 0 {
		return 0
	}
	n := 0
	rest := text
	for len(rest) > 0 {
		r, size := utf8.DecodeRuneInString(rest)
		rest = rest[size:]
		if unicode.IsSpace(r) {
			continue
		}
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			// Consume the whole letter/digit run, tracking how
			// many distinct runes it holds (only the 1-vs-2-vs-3+
			// distinction matters).
			length := 1
			var first, second rune = r, 0
			distinct := 1
			for len(rest) > 0 {
				r2, size2 := utf8.DecodeRuneInString(rest)
				if !unicode.IsLetter(r2) && !unicode.IsDigit(r2) {
					break
				}
				rest = rest[size2:]
				length++
				if distinct == 1 && r2 != first {
					second, distinct = r2, 2
				} else if distinct == 2 && r2 != first && r2 != second {
					distinct = 3
				}
			}
			n += runTokens(length, distinct)
			continue
		}
		// Punctuation, symbols, combining marks: ~1 token each.
		n++
	}
	if n < 1 {
		// Non-empty but all whitespace: still one token, as before.
		return 1
	}
	return n
}

// runTokens is the token cost of one letter/digit run of length runes
// holding distinct distinct runes. See CountTokens for the measured
// basis.
func runTokens(length, distinct int) int {
	if distinct <= 2 {
		// Repetitive: BPE merges repeats, ~4+ runes per token.
		return (length + 3) / 4
	}
	if length <= 12 {
		// A word: about one token however long it is (up to 12).
		return 1
	}
	// A long varied run (URL, base64 ID, hash): ~1.4 runes/token
	// measured, so 2 tokens per 3 runes, rounded up.
	return (2*length + 2) / 3
}
