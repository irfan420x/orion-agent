// Package cost turns token usage into an estimated USD amount.
//
// The price table is DATA, not magic numbers scattered through the
// code: one versioned table (TableVersion + EffectiveDate) holds the
// per-million-token input/output price for every provider/model
// Orion can drive. Prices are ESTIMATES, labelled as such wherever
// they are shown: providers change prices, run peak/off-peak and
// cache-hit variants, and offer discounts Orion cannot see, so the
// number /usage and the footer report is the standard on-demand
// list price at the table's effective date — never the bill. The
// table carries a cache-hit input rate per model (Price.
// CacheHitPerMillion), so a turn the provider reports as cached
// prices its cached prompt tokens at the cache-hit rate; peak /
// off-peak, batch and enterprise rates are still invisible to
// Orion, and a model with no cache-hit rate prices every prompt
// token at the cache-miss rate. The version + date make staleness
// visible: when the table is old, the reader can see it is old.
//
// Lookup is by (provider, model), normalised (lowercase, trimmed).
// A model with no entry is UNKNOWN, never silently $0: reporting
// $0.00 for a paid model would be worse than reporting nothing. The
// one exception is local inference: provider "ollama" is free by
// definition (the user pays for hardware, not tokens), so any ollama
// model prices at $0.
//
// Subagent tokens: a child agent reports one total, with no
// prompt/completion split (see core.Agent.AddSubagentUsage), so the
// split is unknowable at the parent. They are priced at the model's
// OUTPUT rate — the conservative side, since output is the dearer
// meter — and the estimate documents that choice. The split is
// preserved separately (PromptTokens/CompletionTokens on the usage)
// so the priced part of a turn is exact; only the subagent part is
// an approximation.
package cost

import (
	"fmt"
	"math"
	"sort"
	"strings"

	"github.com/irfan/orion/internal/model"
)

// TableVersion identifies this price table; EffectiveDate is the
// date the prices were last checked against the providers' published
// rate cards (YYYY-MM-DD). Bump both together when the prices are
// re-checked: a reader comparing the date against today can tell at
// a glance whether the estimate is fresh.
const (
	TableVersion    = "2026-11-19"
	TableEffective  = "2026-11-19"
	TableSourceNote = "standard on-demand list prices, USD per 1M tokens, checked 2026-11-13 against the providers' published rate cards (DeepSeek, OpenAI, Anthropic); cache-hit input rates added 2026-11-19 from the same rate cards (DeepSeek off-peak figures — peak is 2x; OpenAI cached input is half the input price; Anthropic cache reads are 10% of input); peak/off-peak, batch and enterprise rates are NOT reflected"
)

// Price is one model's rate card: USD per 1,000,000 tokens.
// CacheHitPerMillion is the USD per 1M prompt tokens served from
// the provider's prompt cache. CacheHitKnown distinguishes a
// known $0 cache-read rate (the catalog said "0" — cache reads
// really are free) from no rate at all: without a known rate,
// Estimate prices every prompt token at the (cache-miss) input
// rate — never a discount the table does not know.
type Price struct {
	InputPerMillion    float64 // USD per 1M prompt tokens (cache miss)
	OutputPerMillion   float64 // USD per 1M completion tokens
	CacheHitPerMillion float64 // USD per 1M cached prompt tokens
	CacheHitKnown      bool    // CacheHitPerMillion is a real rate (may be $0)
}

// Table is a versioned price table: provider -> model -> Price.
// The zero Table has no entries; use DefaultTable. entryDates
// carries each entry's own effective date (YYYY-MM-DD): a merged
// live+dated table's entries have different ages per provider —
// OpenRouter's are as fresh as the last fetch, DeepSeek's are as
// old as the dated snapshot — and the staleness warning judges
// each priced bucket by its entry's date, never by the merged
// table's headline date (P2-2). An entry with no recorded date
// falls back to the table's Effective date.
type Table struct {
	Version    string
	Effective  string // YYYY-MM-DD the prices were checked
	entries    map[string]map[string]Price
	entryDates map[string]map[string]string
}

// setEntry installs one price with its effective date.
func (t *Table) setEntry(provider, modelName string, pr Price, date string) {
	if t.entries == nil {
		t.entries = map[string]map[string]Price{}
	}
	if t.entryDates == nil {
		t.entryDates = map[string]map[string]string{}
	}
	if t.entries[provider] == nil {
		t.entries[provider] = map[string]Price{}
	}
	if t.entryDates[provider] == nil {
		t.entryDates[provider] = map[string]string{}
	}
	t.entries[provider][modelName] = pr
	t.entryDates[provider][modelName] = date
}

// entryDate returns the effective date recorded for one entry,
// falling back to the table's headline date.
func (t *Table) entryDate(provider, modelName string) string {
	if byModel, ok := t.entryDates[provider]; ok {
		if d := strings.TrimSpace(byModel[modelName]); d != "" {
			return d
		}
	}
	return t.Effective
}

// DefaultTable returns the versioned price table Orion ships.
// Prices are standard on-demand list prices in USD per 1M tokens
// (see TableSourceNote). Local models cost $0 by definition.
func DefaultTable() *Table {
	t := &Table{Version: TableVersion, Effective: TableEffective, entries: map[string]map[string]Price{}}
	add := func(provider, modelName string, in, out, cacheHit float64) {
		p := strings.ToLower(strings.TrimSpace(provider))
		m := strings.ToLower(strings.TrimSpace(modelName))
		// A non-zero cacheHit in the dated table is a checked
		// rate; 0 means the rate card carried none (unknown).
		t.setEntry(p, m, Price{InputPerMillion: in, OutputPerMillion: out, CacheHitPerMillion: cacheHit, CacheHitKnown: cacheHit > 0}, TableEffective)
	}
	// DeepSeek (api-docs.deepseek.com rate card, via the
	// widely-reported list prices checked 2026-11-13; deepseek-chat
	// $0.28/$0.42, deepseek-reasoner $0.55/$2.19 — cache-miss input).
	// deepseek-flash $0.15/$0.60 is the OFF-PEAK cache-miss input /
	// output price from DeepSeek's Models & Pricing page, checked
	// 2026-11-15 (vision fix): peak hours are 2x ($0.30/$1.20)
	// and cache-hit input is $0.003 off-peak / $0.006 peak — the
	// table holds one price per model, so it holds the off-peak
	// figures, like the other DeepSeek entries. Cache-hit input
	// for the legacy aliases (V3-era chat $0.07, R1-era reasoner
	// $0.14) is from the same rate card.
	add("deepseek", "deepseek-chat", 0.28, 0.42, 0.07)
	add("deepseek", "deepseek-reasoner", 0.55, 2.19, 0.14)
	add("deepseek", "deepseek-flash", 0.15, 0.60, 0.003)
	// OpenRouter (openrouter.ai/api/v1/models, checked 2026-11-19):
	// deepseek/deepseek-chat prompt $0.0000002574/token
	// ($0.2574/1M) and completion $0.0000010287/token
	// ($1.0287/1M), rounded to the table's two decimals.
	// OpenRouter prices the same model per provider route; the
	// table holds the listed model price, like the other entries.
	// No cache-hit rate is carried (0): OpenRouter's cache pricing
	// for this route was not in the checked rate card, so a cached
	// prompt prices at the input rate — never a discount the table
	// does not know.
	add("openrouter", "deepseek/deepseek-chat", 0.26, 1.03, 0)
	// or-free (OpenRouter :free tier, openrouter.ai/api/v1/models,
	// checked 2026-12-11): prompt $0 and completion $0 — the models
	// cost nothing, so the picker can cost-check a switch to them.
	// Gemma-4-31b is an alternate; Nemotron-3-Nano-Reasoning
	// answered live while Gemma's shared pool was rate-limited
	// (429) on 2026-12-11; "or-free" is the local aggregator's
	// virtual cascade id — the model the provider actually runs.
	add("or-free", "google/gemma-4-31b-it:free", 0, 0, 0)
	add("or-free", "nvidia/nemotron-3-nano-omni-30b-a3b-reasoning:free", 0, 0, 0)
	add("or-free", "or-free", 0, 0, 0)
	// OpenAI (openai.com/api/pricing list prices): cached input is
	// half the input price on every model.
	add("openai", "gpt-4o", 2.50, 10.00, 1.25)
	add("openai", "gpt-4o-mini", 0.15, 0.60, 0.075)
	add("openai", "gpt-4.1", 2.00, 8.00, 1.00)
	add("openai", "gpt-4.1-mini", 0.40, 1.60, 0.20)
	add("openai", "o4-mini", 1.10, 4.40, 0.55)
	// Anthropic (anthropic.com/pricing list prices): cache reads
	// are 10% of the input price.
	add("anthropic", "claude-sonnet-4", 3.00, 15.00, 0.30)
	add("anthropic", "claude-sonnet-4-20250514", 3.00, 15.00, 0.30)
	add("anthropic", "claude-sonnet-4-5", 3.00, 15.00, 0.30)
	add("anthropic", "claude-sonnet-4-5-20250929", 3.00, 15.00, 0.30)
	add("anthropic", "claude-opus-4", 15.00, 75.00, 1.50)
	add("anthropic", "claude-opus-4-20250514", 15.00, 75.00, 1.50)
	add("anthropic", "claude-haiku-3-5", 0.80, 4.00, 0.08)
	add("anthropic", "claude-3-5-sonnet", 3.00, 15.00, 0.30)
	add("anthropic", "claude-3-5-sonnet-20241022", 3.00, 15.00, 0.30)
	// Local inference: no per-token bill. (Any ollama model is
	// free — see PriceFor — these entries document the two models
	// Orion itself ships configured.)
	add("ollama", "llama3.1", 0, 0, 0)
	add("ollama", "qwen2.5-0.5b-local", 0, 0, 0)
	return t
}

// Models returns the models the table prices for provider,
// sorted alphabetically, as a fresh slice: mutating the result
// cannot affect the table. An unknown provider (or one with no
// entries) returns nil. The list is the picker's source for
// "which models Orion knows for this provider": every entry is
// a model with a verified price, so a switch to one of them can
// always be cost-checked. The model names are table keys
// (lowercase, as stored by add).
func (t *Table) Models(provider string) []string {
	if t == nil {
		return nil
	}
	byModel, ok := t.entries[strings.ToLower(strings.TrimSpace(provider))]
	if !ok || len(byModel) == 0 {
		return nil
	}
	out := make([]string, 0, len(byModel))
	for m := range byModel {
		out = append(out, m)
	}
	sort.Strings(out)
	return out
}

// PriceFor returns the rate card for provider/model. It reports
// false when the pair is not in the table — the caller must say
// "price unknown", never $0. Lookup order: exact (provider, model),
// then any entry with that model name (a model configured under a
// different provider key, e.g. an OpenAI-compatible gateway serving
// deepseek-chat), then the ollama free fallback for local models.
func (t *Table) PriceFor(provider, modelName string) (Price, bool) {
	pr, _, ok := t.lookup(provider, modelName)
	return pr, ok
}

// lookup is PriceFor plus the matched entry's effective date (""
// for the ollama free fallback, which never goes stale).
func (t *Table) lookup(provider, modelName string) (Price, string, bool) {
	if t == nil {
		return Price{}, "", false
	}
	p := strings.ToLower(strings.TrimSpace(provider))
	m := strings.ToLower(strings.TrimSpace(modelName))
	if p == "" || m == "" {
		return Price{}, "", false
	}
	if byModel, ok := t.entries[p]; ok {
		if pr, ok := byModel[m]; ok {
			return pr, t.entryDate(p, m), true
		}
	}
	// Model-only fallback: the same model served under another
	// provider key. Deterministic (sorted provider keys) so the
	// result never depends on map iteration order.
	providers := make([]string, 0, len(t.entries))
	for k := range t.entries {
		providers = append(providers, k)
	}
	sort.Strings(providers)
	for _, k := range providers {
		if pr, ok := t.entries[k][m]; ok {
			return pr, t.entryDate(k, m), true
		}
	}
	// Local inference is free whatever the model is called.
	if p == "ollama" {
		return Price{}, "", true
	}
	return Price{}, "", false
}

// Estimate prices usage at the (provider, model) rate card: prompt
// tokens at the input rate, completion tokens at the output rate,
// and subagentTokens (whose split is unknown — see the package doc)
// at the output rate. When the usage carries a provider-reported
// cache split (CacheReported), the cache-hit prompt tokens price at
// the model's cache-hit rate and only the remaining prompt tokens
// (prompt − hit) at the input rate — so a cached turn is no longer
// priced as if the whole prompt were a cache miss. A model with no
// cache-hit rate in the table prices every prompt token at the
// input rate, never a discount the table does not know. Tokens the
// provider reported in TotalTokens above prompt + completion +
// subagent — the remainder, e.g. cached tokens a provider counts
// in its total but not in the split — are also priced, at the
// output rate, so no reported token is silently unpriced
// (F-A5-P2-23). It returns false when the price is unknown or any
// count is negative; the caller must then report "unknown", never
// $0. A zero-token usage on a known model estimates $0 and returns
// true.
func (t *Table) Estimate(provider, modelName string, u model.Usage, subagentTokens int) (float64, bool) {
	if u.PromptTokens < 0 || u.CompletionTokens < 0 || u.TotalTokens < 0 || subagentTokens < 0 {
		return 0, false
	}
	pr, ok := t.PriceFor(provider, modelName)
	if !ok {
		return 0, false
	}
	// A non-finite rate is malformed data, never a price: the
	// estimate is unknown, not $NaN (P3).
	for _, rate := range []float64{pr.InputPerMillion, pr.OutputPerMillion, pr.CacheHitPerMillion} {
		if math.IsNaN(rate) || math.IsInf(rate, 0) || rate < 0 {
			return 0, false
		}
	}
	const perMillion = 1_000_000.0
	// The cache split is trusted only when the provider reported
	// it (CacheReported): a hit count without a report is not a
	// measurement. CacheHit() clamps the hit into [0, prompt], so
	// a malformed report can never price more tokens as cached
	// than the prompt contained.
	hit := 0
	if u.CacheReported {
		hit = u.CacheHit()
	}
	hitRate := pr.InputPerMillion
	if pr.CacheHitKnown || pr.CacheHitPerMillion > 0 {
		// A known $0 cache-read rate prices hits at $0; the
		// > 0 arm keeps hand-built tables (rate set, flag
		// unset) pricing as before.
		hitRate = pr.CacheHitPerMillion
	}
	usd := float64(hit)*hitRate/perMillion +
		float64(u.PromptTokens-hit)*pr.InputPerMillion/perMillion +
		float64(u.CompletionTokens)*pr.OutputPerMillion/perMillion +
		float64(subagentTokens)*pr.OutputPerMillion/perMillion
	// The remainder is the provider-reported total minus every
	// token already priced above. It is normally zero (providers
	// report Total = Prompt + Completion, subagent tokens already
	// inside Total); a positive remainder is real spend outside
	// the split, priced at the output rate — the conservative
	// side — rather than dropped. A negative remainder (a
	// provider whose split exceeds its total, or a caller that
	// double-counted subagent tokens) prices as zero extra, never
	// negative.
	if remainder := u.TotalTokens - u.PromptTokens - u.CompletionTokens - subagentTokens; remainder > 0 {
		usd += float64(remainder) * pr.OutputPerMillion / perMillion
	}
	// Defence in depth (pricecap627): finite rates can still
	// overflow to +Inf when multiplied by a huge count. A
	// non-finite estimate is unknown, never $+Inf with ok=true.
	if math.IsNaN(usd) || math.IsInf(usd, 0) {
		return 0, false
	}
	return usd, true
}

// EstimateTotals is Estimate over raw counts, for callers that
// track prompt/completion/subagent separately (e.g. the per-chat
// daily budget) instead of carrying a model.Usage. The total is
// prompt + completion + subagent, so the remainder is zero; use
// EstimateTotalsWithTotal when the provider-reported total exceeds
// the split.
func (t *Table) EstimateTotals(provider, modelName string, prompt, completion, subagent int) (float64, bool) {
	return t.EstimateTotalsWithTotal(provider, modelName, prompt, completion, subagent, prompt+completion+subagent)
}

// EstimateTotalsWithTotal is EstimateTotals with an explicit
// provider-reported total: any remainder (total minus the split)
// is priced at the output rate, like Estimate does.
func (t *Table) EstimateTotalsWithTotal(provider, modelName string, prompt, completion, subagent, total int) (float64, bool) {
	return t.Estimate(provider, modelName, model.Usage{
		PromptTokens:     prompt,
		CompletionTokens: completion,
		TotalTokens:      total,
	}, subagent)
}

// FormatUSD renders an estimated amount for display: four decimals
// under $1 (a day of DeepSeek chat is a fraction of a cent and
// "$0.00" would hide it), two decimals at $1 and above. Callers
// append " (est.)" themselves where the surrounding text does not
// already say the figure is estimated.
func FormatUSD(v float64) string {
	// Non-finite is unknown (pricecap627): NaN slips past both
	// comparisons below and would render "$NaN", +Inf "$+Inf",
	// -Inf a false "$0.0000" — unknown is never $0.
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return "unknown"
	}
	if v < 0 {
		v = 0
	}
	if v < 1 {
		return fmt.Sprintf("$%.4f", v)
	}
	return fmt.Sprintf("$%.2f", v)
}
