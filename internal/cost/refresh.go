// Live price refresh (M-F2, P3-2).
//
// The dated table in cost.go is the offline fallback: providers
// that expose no pricing endpoint (DeepSeek, OpenAI, Anthropic
// publish rate cards, not a pricing API) keep their dated entries,
// and /usage warns when that table is stale (StalenessWarning).
// OpenRouter DOES expose pricing — its public /api/v1/models
// catalog carries per-token prompt/completion prices for every
// model it routes, no key required — so Orion fetches it (at
// daemon startup, off the turn path) and merges it over the dated
// table: a model added after the snapshot prices correctly, and
// the concrete free models behind the or-free aggregator price at
// their real $0 instead of "unknown".
//
// The merge is conservative: a catalog entry with missing,
// unparseable or negative pricing (OpenRouter lists dynamic
// routes such as openrouter/auto at -1) is skipped, so that model
// stays UNKNOWN — never $0, never negative. A failed fetch changes
// nothing: the dated table stays in force and its staleness
// warning says so.
package cost

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"
)

// StaleAfterDays is how old the price table may get before /usage
// warns that the estimate may lag the providers' current prices.
// Two weeks: list prices move on model launches, and the warning
// is cheap — it names the effective date so the reader can judge.
const StaleAfterDays = 14

// DefaultOpenRouterModelsURL is the public pricing catalog.
const DefaultOpenRouterModelsURL = "https://openrouter.ai/api/v1/models"

// maxCatalogBytes caps a catalog response (the real catalog is a
// few MB); a larger body is refused, not truncated into bad data.
const maxCatalogBytes = 16 << 20

// HTTPDoer is the slice of http.Client the fetch needs, so tests
// drive it against a fake endpoint and no paid call is ever made
// (the catalog is a free, keyless GET).
type HTTPDoer interface {
	Do(req *http.Request) (*http.Response, error)
}

// ageDaysOf reports how many whole days old an effective date
// (YYYY-MM-DD) is at now. ok is false when the date does not parse.
func ageDaysOf(date string, now time.Time) (int, bool) {
	eff, err := time.Parse("2006-01-02", strings.TrimSpace(date))
	if err != nil {
		return 0, false
	}
	days := int(now.UTC().Sub(eff).Hours() / 24)
	if days < 0 {
		days = 0
	}
	return days, true
}

// AgeDays reports how many whole days old the table's headline
// effective date is at now. ok is false when the date does not
// parse. Per-entry ages (StalenessWarning buckets) may differ.
func (t *Table) AgeDays(now time.Time) (int, bool) {
	if t == nil {
		return 0, false
	}
	return ageDaysOf(t.Effective, now)
}

// PriceBucket names one priced (provider, model) bucket whose
// freshness StalenessWarning should judge — typically a budget
// day-usage bucket being priced in /usage.
type PriceBucket struct {
	Provider string
	Model    string
}

// StalenessWarning returns the /usage warning line when prices
// are older than StaleAfterDays (or a date is unreadable), else
// "". With buckets, each bucket is judged by ITS entry's
// effective date (P2-2): after a live OpenRouter refresh the
// merged table's headline date is fresh, but a DeepSeek bucket
// still prices from the dated snapshot and must still warn —
// while a live-priced bucket stays quiet. An unknown-model
// bucket is judged by its provider's oldest entry date; ollama
// (free by definition) never warns.
// Without buckets the whole table is judged by its OLDEST entry
// date, so a merged table cannot hide dated entries behind a
// fresh headline either. The warning names the stale buckets and
// their dates, so freshness is judged from facts, not vibes.
func (t *Table) StalenessWarning(now time.Time, buckets ...PriceBucket) string {
	if t == nil {
		return ""
	}
	if len(buckets) == 0 {
		oldest := t.Effective
		for provider, byModel := range t.entries {
			for m := range byModel {
				if d := t.entryDate(provider, m); d < oldest {
					oldest = d
				}
			}
		}
		age, ok := ageDaysOf(oldest, now)
		if !ok {
			return fmt.Sprintf("⚠️ Price table date %q is unreadable — cost estimates may be stale.", oldest)
		}
		if age <= StaleAfterDays {
			return ""
		}
		return fmt.Sprintf("⚠️ Price table is stale (oldest prices effective %s, %d days old) — estimates may lag current provider prices.", oldest, age)
	}
	var stale []string
	seen := map[string]bool{}
	for _, b := range buckets {
		provider := strings.ToLower(strings.TrimSpace(b.Provider))
		modelName := strings.ToLower(strings.TrimSpace(b.Model))
		key := provider + "/" + modelName
		if seen[key] {
			continue
		}
		seen[key] = true
		if provider == "ollama" {
			continue // local inference is $0 by definition, never stale
		}
		_, date, ok := t.lookup(provider, modelName)
		if !ok {
			// Unknown model: judge by the provider's oldest
			// entry date — before a live refresh, an
			// openrouter bucket the dated table never knew
			// is exactly the staleness the warning exists
			// for. A provider with no entries at all has
			// no date to judge.
			for m := range t.entries[provider] {
				if d := t.entryDate(provider, m); date == "" || d < date {
					date = d
				}
			}
			if date == "" {
				continue
			}
		}
		age, parsed := ageDaysOf(date, now)
		switch {
		case !parsed:
			stale = append(stale, fmt.Sprintf("%s (date %q unreadable)", key, date))
		case age > StaleAfterDays:
			stale = append(stale, fmt.Sprintf("%s (effective %s, %d days old)", key, date, age))
		}
	}
	if len(stale) == 0 {
		return ""
	}
	sort.Strings(stale)
	return fmt.Sprintf("⚠️ Prices are stale for %s — no live pricing for those providers, so estimates may lag current provider prices.", strings.Join(stale, ", "))
}

// FetchOpenRouterTable fetches the OpenRouter model catalog from
// url (DefaultOpenRouterModelsURL when empty) and returns it as a
// price Table effective on now's UTC date. Prices arrive as
// per-token decimal strings; they are stored per million, like
// the dated table. Entries with missing/unparseable/negative
// pricing are skipped (unknown, never $0). An HTTP or decode
// failure is an error: the caller keeps the dated table.
func FetchOpenRouterTable(ctx context.Context, client HTTPDoer, url string, now time.Time) (*Table, error) {
	if client == nil {
		client = http.DefaultClient
	}
	if strings.TrimSpace(url) == "" {
		url = DefaultOpenRouterModelsURL
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, fmt.Errorf("cost: price catalog request: %w", err)
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("cost: fetching price catalog: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("cost: price catalog returned HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxCatalogBytes+1))
	if err != nil {
		return nil, fmt.Errorf("cost: reading price catalog: %w", err)
	}
	if len(body) > maxCatalogBytes {
		return nil, fmt.Errorf("cost: price catalog exceeds %d bytes", maxCatalogBytes)
	}
	var catalog struct {
		Data []struct {
			ID      string `json:"id"`
			Pricing struct {
				Prompt         string `json:"prompt"`
				Completion     string `json:"completion"`
				InputCacheRead string `json:"input_cache_read"`
			} `json:"pricing"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &catalog); err != nil {
		return nil, fmt.Errorf("cost: decoding price catalog: %w", err)
	}
	date := now.UTC().Format("2006-01-02")
	t := &Table{
		Version:   "live-" + date,
		Effective: date,
		entries:   map[string]map[string]Price{"openrouter": {}},
	}
	for _, m := range catalog.Data {
		id := strings.ToLower(strings.TrimSpace(m.ID))
		if id == "" {
			continue
		}
		in, okIn := parsePerToken(m.Pricing.Prompt)
		out, okOut := parsePerToken(m.Pricing.Completion)
		if !okIn || !okOut {
			// Dynamic (-1), missing or malformed pricing: the
			// model stays unknown, never $0.
			continue
		}
		price := Price{InputPerMillion: in, OutputPerMillion: out}
		if cache, ok := parsePerToken(m.Pricing.InputCacheRead); ok {
			// Kept even when "0": a genuinely free cache read
			// is a known $0 rate, not a missing one (P3).
			price.CacheHitPerMillion = cache
			price.CacheHitKnown = true
		}
		t.setEntry("openrouter", id, price, date)
	}
	if len(t.entries["openrouter"]) == 0 {
		return nil, fmt.Errorf("cost: price catalog carried no usable pricing")
	}
	return t, nil
}

// maxCatalogPerMillion caps a catalog rate at $100,000 per million
// tokens (pricecap627): over 1000x the dearest dated rate ($75/M),
// generous for any future frontier model, while a finite-but-absurd
// catalog value ("1e290") or a conversion overflow to +Inf
// ("1e300") is malformed data — unknown, never a known price that
// floods /usage with hundreds of digits.
const maxCatalogPerMillion = 100_000

// parsePerToken converts a per-token decimal string to USD per
// million tokens. Empty, unparseable, negative (the
// dynamic-pricing sentinel), non-finite and absurdly large
// (over maxCatalogPerMillion) values report ok=false.
func parsePerToken(s string) (float64, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, false
	}
	v, err := strconv.ParseFloat(s, 64)
	// ParseFloat accepts "NaN"/"+Inf" and NaN < 0 is false, so
	// non-finite values need the explicit check (P3): a NaN
	// price would otherwise estimate $NaN with ok=true.
	if err != nil || v < 0 || math.IsNaN(v) || math.IsInf(v, 0) {
		return 0, false
	}
	// Rounded to micro-dollar precision so 0.0000001/token is
	// exactly $0.10/M, not float dust.
	perMillion := math.Round(v*1e12) / 1e6
	if math.IsNaN(perMillion) || math.IsInf(perMillion, 0) || perMillion > maxCatalogPerMillion {
		return 0, false
	}
	return perMillion, true
}

// Merged returns a new table: t's entries overlaid with other's
// (live prices win where both know a model), carrying the newer
// headline effective date and other's version when other is the
// fresher table. Per-entry dates ride along (see Table), so the
// fresh headline never masks dated-only entries. Neither input
// is mutated, so the dated fallback stays intact for the next
// merge.
func (t *Table) Merged(other *Table) *Table {
	out := &Table{entries: map[string]map[string]Price{}}
	overlay := func(src *Table) {
		if src == nil {
			return
		}
		for provider, byModel := range src.entries {
			for m, pr := range byModel {
				// Each entry keeps its own effective date, so
				// dated-only providers stay visibly dated after
				// a live merge (P2-2).
				out.setEntry(provider, m, pr, src.entryDate(provider, m))
			}
		}
	}
	overlay(t)
	overlay(other)
	if t != nil {
		out.Version, out.Effective = t.Version, t.Effective
	}
	if other != nil && other.Effective >= out.Effective {
		out.Version, out.Effective = other.Version, other.Effective
	}
	return out
}
