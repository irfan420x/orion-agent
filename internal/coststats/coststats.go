// Package coststats is the aggregate cost baseline (M-H1): it
// aggregates the daemon log's per-turn usage records (parsed by
// internal/failstats, the M-G1 reader) into the measurement every
// later Phase H milestone reports deltas against — tokens/turn
// distribution (median, p90), steps/turn, cache-hit rate per
// provider, side-call spend share, and the top-10 expensive turn
// shapes. Measurement first, optimisation second: no token saving
// is claimed without this baseline at equal task success.
//
// Honesty rules, by construction:
//
//   - Cache-hit is per provider, same-provider only, and its
//     denominator is only the prompt tokens of turns carrying
//     the M-H1 cache_reported=1 tag. Legacy turns (no tag) are
//     excluded entirely and disclosed as a count: admitting them
//     only when cached>0 conditions the denominator on a hit and
//     overstates the rate (probe: true 5% reported as 50%), and
//     pooling eras mixes denominators. An unreported cached=0 is
//     unknown, never a 0% hit — the provider-confounded
//     comparison the upgrade plan forbids quoting.
//   - Side-call spend (memory selector, extraction, compaction)
//     was folded into the turn total with no log tag before M-H1,
//     so historical turns are unknown, never assumed zero. The
//     share is computed only over turns carrying the side= tag
//     (same for subagent=).
//   - Estimated vs provider-reported spend stays split: a median
//     built on heuristic counts says so.
//   - Refused turns spent nothing and are counted separately,
//     never as zero-token turns dragging the median. Corrupt
//     records are excluded and counted. Thin data (<100 turns,
//     the M-G1 threshold) is flagged, not dressed as a baseline.
//
// The report is aggregate-only: no chat ids, no message text.
// Provider/model names come from log input, so they are validated
// to a bounded charset before printing (a crafted value must not
// leak verbatim or explode cardinality).
package coststats

import (
	"fmt"
	"io"
	"sort"
	"strings"
	"time"

	"github.com/irfan/orion/internal/failstats"
)

// ThinThreshold mirrors failstats.ThinThreshold: below this many
// turns the distribution is indicative, not a baseline.
const ThinThreshold = failstats.ThinThreshold

// TopShapesLimit caps the expensive-shape table.
const TopShapesLimit = 10

// Distribution is a nearest-rank summary of one per-turn metric.
// Median is the middle value (mean of the two middles on even n);
// P90 is the nearest-rank 90th percentile (the value at rank
// ceil(0.9*n) in ascending order) — the expensive tail Phase H
// targets, stated as an observed turn, never interpolated.
type Distribution struct {
	N      int     `json:"n"`
	Min    float64 `json:"min"`
	Median float64 `json:"median"`
	P90    float64 `json:"p90"`
	Max    float64 `json:"max"`
	Mean   float64 `json:"mean"`
}

func distribution(values []float64) Distribution {
	if len(values) == 0 {
		return Distribution{}
	}
	sorted := append([]float64(nil), values...)
	sort.Float64s(sorted)
	d := Distribution{N: len(sorted), Min: sorted[0], Max: sorted[len(sorted)-1]}
	mid := len(sorted) / 2
	if len(sorted)%2 == 1 {
		d.Median = sorted[mid]
	} else {
		d.Median = (sorted[mid-1] + sorted[mid]) / 2
	}
	rank := (9*len(sorted) + 9) / 10 // ceil(0.9*n), at least 1
	if rank < 1 {
		rank = 1
	}
	d.P90 = sorted[rank-1]
	sum := 0.0
	for _, v := range sorted {
		sum += v
	}
	d.Mean = sum / float64(len(sorted))
	return d
}

// ProviderStat is one provider's row. CacheHitRate is nil when no
// turn from this provider reported a cache split (unknown, not 0).
type ProviderStat struct {
	Provider           string   `json:"provider"`
	Turns              int      `json:"turns"`
	TotalTokens        int      `json:"total_tokens"`
	PromptTokens       int      `json:"prompt_tokens"`
	CachedTokens       int      `json:"cached_tokens"`
	CacheHitRate       *float64 `json:"cache_hit_rate"`
	CachePromptTokens  int      `json:"cache_prompt_tokens"`
	CacheReportedTurns int      `json:"cache_reported_turns"`
	CacheUnknownTurns  int      `json:"cache_unknown_turns"` // tagged cache_reported=0
	CacheLegacyTurns   int      `json:"cache_legacy_turns"`  // no tag: excluded from the rate
	MedianTokens       float64  `json:"median_tokens"`
	P90Tokens          float64  `json:"p90_tokens"`
	MedianSteps        float64  `json:"median_steps"`
}

// ShareStat is a tagged sub-spend (side-calls, subagents): tokens
// and share over the turns that carry the tag. Share is nil when
// no turn is tagged (historical logs: unknown, not zero).
type ShareStat struct {
	KnownTurns   int      `json:"known_turns"`
	UnknownTurns int      `json:"unknown_turns"`
	Tokens       int      `json:"tokens"`
	Share        *float64 `json:"share"`
}

// SourceStat splits spend by count provenance (M-F10): measured
// by the provider vs estimated by the heuristic.
type SourceStat struct {
	Source string  `json:"source"`
	Turns  int     `json:"turns"`
	Tokens int     `json:"tokens"`
	Share  float64 `json:"share"`
}

// ShapeStat is one expensive turn shape: the same
// provider/model/steps/tools combination, aggregated. Shapes —
// not individual turns — are what an optimisation can target.
type ShapeStat struct {
	Provider    string  `json:"provider"`
	Model       string  `json:"model"`
	Steps       int     `json:"steps"`
	Tools       int     `json:"tools"`
	Turns       int     `json:"turns"`
	TotalTokens int     `json:"total_tokens"`
	MeanTokens  float64 `json:"mean_tokens"`
	MaxTokens   int     `json:"max_tokens"`
	Share       float64 `json:"share"`
}

// Report is the aggregated cost baseline. It marshals directly
// to the --json output; slices are always non-nil so JSON shows
// [] rather than null.
type Report struct {
	Turns            int            `json:"turns"` // usage turns aggregated
	Refused          int            `json:"refused"`
	Corrupt          int            `json:"corrupt"`
	Thin             bool           `json:"thin"`
	From             time.Time      `json:"from"`
	To               time.Time      `json:"to"`
	TotalTokens      int            `json:"total_tokens"`
	PromptTokens     int            `json:"prompt_tokens"`
	CompletionTokens int            `json:"completion_tokens"`
	CachedTokens     int            `json:"cached_tokens"`
	Tokens           Distribution   `json:"tokens"`
	Steps            Distribution   `json:"steps"`
	LatencyMs        Distribution   `json:"latency_ms"`
	Providers        []ProviderStat `json:"providers"`
	// Turn-log instrumentation distributions (hist_tok/recall/
	// revealed/tool_bytes/tool_max/cap_hits tags), computed only
	// over turns carrying each tag: a legacy turn is unknown,
	// never a measured zero. InstrumentedTurns counts turns
	// carrying the full tag set the writer emits;
	// UninstrumentedTurns is the disclosed remainder.
	InstrumentedTurns   int          `json:"instrumented_turns"`
	UninstrumentedTurns int          `json:"uninstrumented_turns"`
	HistoryTokens       Distribution `json:"hist_tok"`
	RecallItems         Distribution `json:"recall_items"`
	RevealedTools       Distribution `json:"revealed_tools"`
	ToolResultBytes     Distribution `json:"tool_result_bytes"`
	ToolResultMaxBytes  Distribution `json:"tool_result_max_bytes"`
	ToolCapHits         int          `json:"tool_cap_hits"`
	ToolCapHitTurns     int          `json:"tool_cap_hit_turns"`
	Side                ShareStat    `json:"side"`
	Subagent            ShareStat    `json:"subagent"`
	Sources             []SourceStat `json:"sources"`
	TopShapes           []ShapeStat  `json:"top_shapes"`
	Notes               []string     `json:"notes,omitempty"`
}

// validName bounds a provider/model value read from log input:
// the writer emits config names (vendor/model:free shapes), so
// anything outside a conservative charset or length is crafted
// input and collapses to "(invalid)" instead of printing.
func validName(s string) string {
	if s == "" {
		return "(unknown)"
	}
	if len(s) > 128 {
		return "(invalid)"
	}
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
		case strings.ContainsRune("._/:+-", r):
		default:
			return "(invalid)"
		}
	}
	return s
}

func validSource(s string) string {
	switch s {
	case "provider", "estimated", "mixed":
		return s
	default:
		return "unknown"
	}
}

type providerAgg struct {
	stat           ProviderStat
	tokens         []float64
	steps          []float64
	reportedCached int
}

type shapeKey struct {
	provider, model string
	steps, tools    int
}

// Aggregate builds the report from parsed turn records. Refused
// and corrupt records are counted, never aggregated; every other
// record is one finished turn's spend, legacy lines included
// (their cost fields predate the outcome fields).
func Aggregate(turns []failstats.TurnRecord) Report {
	rep := Report{
		Providers: []ProviderStat{},
		Sources:   []SourceStat{},
		TopShapes: []ShapeStat{},
	}
	var tokenVals, stepVals, latencyVals []float64
	var histVals, recallVals, revealedVals, toolByteVals, toolMaxVals []float64
	providers := map[string]*providerAgg{}
	sources := map[string]*SourceStat{}
	shapes := map[shapeKey]*ShapeStat{}
	var sideTurnTokens, subagentTurnTokens, jointClamped int

	for _, t := range turns {
		switch {
		case t.Outcome == failstats.OutcomeRefused:
			rep.Refused++
			continue
		case t.Corrupt || corruptField(t.Tokens) || corruptField(t.Prompt) ||
			corruptField(t.Completion) || corruptField(t.Cached) ||
			corruptField(t.Steps) || corruptField(t.ToolCalls) ||
			corruptField(t.SideTokens) || corruptField(t.SubagentTokens) ||
			corruptField(t.HistoryTokens) || corruptField(t.RecallItems) ||
			corruptField(t.RevealedTools) || corruptField(t.ToolResultBytes) ||
			corruptField(t.ToolResultMaxBytes) || corruptField(t.ToolCapHits) ||
			(t.HasToolResultBytes && t.HasToolResultMaxBytes && t.ToolResultMaxBytes > t.ToolResultBytes):
			rep.Corrupt++
			continue
		}
		rep.Turns++
		if !t.Time.IsZero() {
			if rep.From.IsZero() || t.Time.Before(rep.From) {
				rep.From = t.Time
			}
			if t.Time.After(rep.To) {
				rep.To = t.Time
			}
		}
		cached := t.Cached
		if cached > t.Prompt {
			cached = t.Prompt // malformed report: never >100% hit
		}
		if cached < 0 {
			cached = 0
		}
		rep.TotalTokens += t.Tokens
		rep.PromptTokens += t.Prompt
		rep.CompletionTokens += t.Completion
		rep.CachedTokens += cached
		tokenVals = append(tokenVals, float64(t.Tokens))
		stepVals = append(stepVals, float64(t.Steps))
		if t.HasLatency { // absent latency is unknown, not 0ms (P3-4)
			latencyVals = append(latencyVals, float64(t.Latency.Milliseconds()))
		}
		// Instrumentation: each distribution takes only turns
		// carrying its tag (legacy absence is unknown).
		if t.HasHistoryTokens && t.HasRecallItems && t.HasRevealedTools &&
			t.HasToolResultBytes && t.HasToolResultMaxBytes && t.HasToolCapHits {
			rep.InstrumentedTurns++
		} else {
			rep.UninstrumentedTurns++
		}
		if t.HasHistoryTokens {
			histVals = append(histVals, float64(t.HistoryTokens))
		}
		if t.HasRecallItems {
			recallVals = append(recallVals, float64(t.RecallItems))
		}
		if t.HasRevealedTools {
			revealedVals = append(revealedVals, float64(t.RevealedTools))
		}
		if t.HasToolResultBytes {
			toolByteVals = append(toolByteVals, float64(t.ToolResultBytes))
		}
		if t.HasToolResultMaxBytes {
			toolMaxVals = append(toolMaxVals, float64(t.ToolResultMaxBytes))
		}
		if t.HasToolCapHits {
			rep.ToolCapHits += t.ToolCapHits
			if t.ToolCapHits > 0 {
				rep.ToolCapHitTurns++
			}
		}

		provider := validName(t.Provider)
		pa := providers[provider]
		if pa == nil {
			pa = &providerAgg{stat: ProviderStat{Provider: provider}}
			providers[provider] = pa
		}
		pa.stat.Turns++
		pa.stat.TotalTokens += t.Tokens
		pa.stat.PromptTokens += t.Prompt
		pa.stat.CachedTokens += cached
		pa.tokens = append(pa.tokens, float64(t.Tokens))
		pa.steps = append(pa.steps, float64(t.Steps))
		// Only a cache_reported=1 tag enters the denominator.
		// Legacy turns (no tag) are excluded entirely — never
		// hit-conditioned, never pooled with the tagged era —
		// and disclosed as their own count (P2-2).
		switch {
		case t.HasCacheReported && t.CacheReported:
			pa.stat.CacheReportedTurns++
			covered := t.Prompt
			if t.HasCacheCovered {
				covered = min(t.Prompt, max(0, t.CacheCovered))
				cached = min(cached, covered)
			} else if t.HasCachePrompt {
				covered = t.CachePrompt
			}
			pa.stat.CachePromptTokens += covered
			pa.reportedCached += cached
		case t.HasCacheReported:
			pa.stat.CacheUnknownTurns++
		default:
			pa.stat.CacheLegacyTurns++
		}

		src := validSource(t.Source)
		ss := sources[src]
		if ss == nil {
			ss = &SourceStat{Source: src}
			sources[src] = ss
		}
		ss.Turns++
		ss.Tokens += t.Tokens

		key := shapeKey{provider, validName(t.Model), t.Steps, t.ToolCalls}
		sh := shapes[key]
		if sh == nil {
			sh = &ShapeStat{Provider: key.provider, Model: key.model, Steps: key.steps, Tools: key.tools}
			shapes[key] = sh
		}
		sh.Turns++
		sh.TotalTokens += t.Tokens
		if t.Tokens > sh.MaxTokens {
			sh.MaxTokens = t.Tokens
		}

		sidePart, subPart := clampShare(t.SideTokens, t.Tokens), clampShare(t.SubagentTokens, t.Tokens)
		if t.HasSide && t.HasSubagent && sidePart+subPart > t.Tokens {
			// Both are parts of the same total: scale jointly
			// (proportional, ratio preserved) so the shares can
			// never sum past 100%, and flag it (P3-5).
			jointClamped++
			scaled := sidePart * t.Tokens / (sidePart + subPart)
			sidePart, subPart = scaled, t.Tokens-scaled
		}
		if t.HasSide {
			rep.Side.KnownTurns++
			rep.Side.Tokens += sidePart
			sideTurnTokens += t.Tokens
		} else {
			rep.Side.UnknownTurns++
		}
		if t.HasSubagent {
			rep.Subagent.KnownTurns++
			rep.Subagent.Tokens += subPart
			subagentTurnTokens += t.Tokens
		} else {
			rep.Subagent.UnknownTurns++
		}
	}

	if jointClamped > 0 {
		rep.Notes = append(rep.Notes, fmt.Sprintf(
			"side+subagent exceeded the turn total on %d turn(s); scaled jointly so shares sum to at most 100%%", jointClamped))
	}
	rep.Thin = rep.Turns < ThinThreshold
	rep.Tokens = distribution(tokenVals)
	rep.Steps = distribution(stepVals)
	rep.LatencyMs = distribution(latencyVals)
	rep.HistoryTokens = distribution(histVals)
	rep.RecallItems = distribution(recallVals)
	rep.RevealedTools = distribution(revealedVals)
	rep.ToolResultBytes = distribution(toolByteVals)
	rep.ToolResultMaxBytes = distribution(toolMaxVals)
	if sideTurnTokens > 0 {
		share := float64(rep.Side.Tokens) / float64(sideTurnTokens)
		rep.Side.Share = &share
	}
	if subagentTurnTokens > 0 {
		share := float64(rep.Subagent.Tokens) / float64(subagentTurnTokens)
		rep.Subagent.Share = &share
	}

	for _, pa := range providers {
		pa.stat.MedianTokens = distribution(pa.tokens).Median
		pa.stat.P90Tokens = distribution(pa.tokens).P90
		pa.stat.MedianSteps = distribution(pa.steps).Median
		if pa.stat.CachePromptTokens > 0 {
			rate := float64(pa.reportedCached) / float64(pa.stat.CachePromptTokens)
			pa.stat.CacheHitRate = &rate
		}
		rep.Providers = append(rep.Providers, pa.stat)
	}
	sort.Slice(rep.Providers, func(i, j int) bool {
		if rep.Providers[i].TotalTokens != rep.Providers[j].TotalTokens {
			return rep.Providers[i].TotalTokens > rep.Providers[j].TotalTokens
		}
		return rep.Providers[i].Provider < rep.Providers[j].Provider
	})

	for _, ss := range sources {
		if rep.TotalTokens > 0 {
			ss.Share = float64(ss.Tokens) / float64(rep.TotalTokens)
		}
		rep.Sources = append(rep.Sources, *ss)
	}
	sort.Slice(rep.Sources, func(i, j int) bool {
		if rep.Sources[i].Tokens != rep.Sources[j].Tokens {
			return rep.Sources[i].Tokens > rep.Sources[j].Tokens
		}
		return rep.Sources[i].Source < rep.Sources[j].Source
	})

	for _, sh := range shapes {
		sh.MeanTokens = float64(sh.TotalTokens) / float64(sh.Turns)
		if rep.TotalTokens > 0 {
			sh.Share = float64(sh.TotalTokens) / float64(rep.TotalTokens)
		}
		rep.TopShapes = append(rep.TopShapes, *sh)
	}
	sort.Slice(rep.TopShapes, func(i, j int) bool {
		a, b := rep.TopShapes[i], rep.TopShapes[j]
		if a.TotalTokens != b.TotalTokens {
			return a.TotalTokens > b.TotalTokens
		}
		if a.Provider != b.Provider {
			return a.Provider < b.Provider
		}
		if a.Model != b.Model {
			return a.Model < b.Model
		}
		if a.Steps != b.Steps {
			return a.Steps < b.Steps
		}
		return a.Tools < b.Tools
	})
	if len(rep.TopShapes) > TopShapesLimit {
		rep.TopShapes = rep.TopShapes[:TopShapesLimit]
	}
	return rep
}

// corruptField reports a numeric field outside the sanity range
// the parser enforces (failstats.MaxTurnFieldValue) — defence in
// depth for hand-built records, so no accumulator can wrap (P2-3).
func corruptField(n int) bool { return n < 0 || n > failstats.MaxTurnFieldValue }

// clampShare bounds a tagged sub-spend into [0, turn total]: the
// tag is part of the total by construction, so a larger value is
// malformed input, never a >100% share.
func clampShare(part, total int) int {
	if part < 0 {
		return 0
	}
	if part > total {
		return total
	}
	return part
}

// Format writes the human report: sample size and range first,
// the thin-data warning when it applies, then distribution,
// per-provider cache-hit, side-call share, source split and the
// top expensive shapes. Unknowns are stated as unknown.
func Format(w io.Writer, rep Report) {
	fmt.Fprintf(w, "Orion cost baseline (M-H1)\n")
	for _, note := range rep.Notes {
		fmt.Fprintf(w, "note: %s\n", note)
	}
	if rep.Turns == 0 {
		fmt.Fprintf(w, "turns: 0 turn records found — no per-turn usage lines to aggregate yet\n")
	} else if rep.From.IsZero() {
		fmt.Fprintf(w, "turns: %d turn records (no valid timestamps)\n", rep.Turns)
	} else {
		fmt.Fprintf(w, "turns: %d turn records, %s .. %s\n",
			rep.Turns, rep.From.Format("2006-01-02 15:04"), rep.To.Format("2006-01-02 15:04"))
	}
	fmt.Fprintf(w, "refused: %d, corrupt excluded: %d\n", rep.Refused, rep.Corrupt)
	if rep.Thin {
		fmt.Fprintf(w, "WARNING thin data: %d turns < %d target — indicative, not a baseline yet\n",
			rep.Turns, ThinThreshold)
	}
	if rep.Turns == 0 {
		return
	}
	fmt.Fprintf(w, "total tokens: %d (prompt %d, completion %d, cached %d)\n",
		rep.TotalTokens, rep.PromptTokens, rep.CompletionTokens, rep.CachedTokens)
	fmt.Fprintf(w, "tokens/turn: median %.0f, p90 %.0f, mean %.0f, min %.0f, max %.0f\n",
		rep.Tokens.Median, rep.Tokens.P90, rep.Tokens.Mean, rep.Tokens.Min, rep.Tokens.Max)
	fmt.Fprintf(w, "steps/turn: median %.1f, p90 %.0f, mean %.2f, max %.0f\n",
		rep.Steps.Median, rep.Steps.P90, rep.Steps.Mean, rep.Steps.Max)
	fmt.Fprintf(w, "latency/turn: median %.0fms, p90 %.0fms (n=%d with latency)\n", rep.LatencyMs.Median, rep.LatencyMs.P90, rep.LatencyMs.N)

	fmt.Fprintf(w, "\nper provider (cache-hit same-provider only, reported turns only):\n")
	for _, p := range rep.Providers {
		hit := "cache-hit unknown (no reported split)"
		if p.CacheHitRate != nil {
			hit = fmt.Sprintf("cache-hit %.1f%% of reported prompt", 100**p.CacheHitRate)
			if p.PromptTokens > 0 {
				hit += fmt.Sprintf(" (coverage %.1f%%)", 100*float64(p.CachePromptTokens)/float64(p.PromptTokens))
			}
		}
		fmt.Fprintf(w, "  %-16s turns %4d  tokens %8d  median %.0f  p90 %.0f  steps median %.1f  %s (reported %d, unknown %d, legacy excluded %d)\n",
			p.Provider, p.Turns, p.TotalTokens, p.MedianTokens, p.P90Tokens, p.MedianSteps, hit,
			p.CacheReportedTurns, p.CacheUnknownTurns, p.CacheLegacyTurns)
	}

	fmt.Fprintf(w, "\n")
	if rep.InstrumentedTurns == 0 {
		fmt.Fprintf(w, "instrumentation unknown: %d turns predate the hist_tok/recall/revealed/tool_bytes/tool_max/cap_hits tags — not assumed zero\n",
			rep.UninstrumentedTurns)
	} else {
		fmt.Fprintf(w, "instrumentation (%d tagged turns, %d uninstrumented legacy turns excluded):\n",
			rep.InstrumentedTurns, rep.UninstrumentedTurns)
		fmt.Fprintf(w, "  hist_tok/turn: median %.0f, p90 %.0f, max %.0f (history-window fill at turn start)\n",
			rep.HistoryTokens.Median, rep.HistoryTokens.P90, rep.HistoryTokens.Max)
		fmt.Fprintf(w, "  recall items/turn: median %.1f, p90 %.0f, max %.0f\n",
			rep.RecallItems.Median, rep.RecallItems.P90, rep.RecallItems.Max)
		fmt.Fprintf(w, "  revealed tools: median %.1f, p90 %.0f, max %.0f (session set at turn end)\n",
			rep.RevealedTools.Median, rep.RevealedTools.P90, rep.RevealedTools.Max)
		fmt.Fprintf(w, "  tool_bytes/turn: median %.0f, p90 %.0f, max %.0f; tool_max median %.0f, p90 %.0f, max %.0f\n",
			rep.ToolResultBytes.Median, rep.ToolResultBytes.P90, rep.ToolResultBytes.Max,
			rep.ToolResultMaxBytes.Median, rep.ToolResultMaxBytes.P90, rep.ToolResultMaxBytes.Max)
		fmt.Fprintf(w, "  cap_hits: %d truncated results over %d turns (registry cap only)\n",
			rep.ToolCapHits, rep.ToolCapHitTurns)
	}

	writeShare(w, "side-call", rep.Side)
	writeShare(w, "subagent", rep.Subagent)

	fmt.Fprintf(w, "\ncount source (provider-reported vs estimated):\n")
	for _, s := range rep.Sources {
		fmt.Fprintf(w, "  %-10s turns %4d  tokens %8d  %5.1f%%\n", s.Source, s.Turns, s.Tokens, 100*s.Share)
	}

	fmt.Fprintf(w, "\ntop %d expensive turn shapes (provider/model steps tools):\n", len(rep.TopShapes))
	for i, sh := range rep.TopShapes {
		fmt.Fprintf(w, "  %2d. %s/%s steps=%d tools=%d turns=%d total=%d mean=%.0f max=%d share=%.1f%%\n",
			i+1, sh.Provider, sh.Model, sh.Steps, sh.Tools, sh.Turns, sh.TotalTokens, sh.MeanTokens, sh.MaxTokens, 100*sh.Share)
	}
}

func writeShare(w io.Writer, label string, s ShareStat) {
	if s.Share == nil {
		fmt.Fprintf(w, "%s share unknown: %d turns predate the tag, %d tagged — not assumed zero\n",
			label, s.UnknownTurns, s.KnownTurns)
		return
	}
	fmt.Fprintf(w, "%s share: %.1f%% (%d tokens over %d tagged turns; %d untagged turns unknown)\n",
		label, 100**s.Share, s.Tokens, s.KnownTurns, s.UnknownTurns)
}
