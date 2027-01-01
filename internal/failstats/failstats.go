// Package failstats is the failure-trace baseline (M-G1): it reads
// Orion's real per-turn records and error log, judges each turn
// pass/fail, and reports first-error categories with rates — the
// error-analysis loop (collect traces, label the first thing that
// went wrong, compute rates) as a repeatable command instead of a
// one-off reading.
//
// Sources, both already on disk under the data dir:
//
//   - the daemon log's per-turn lines: "turn usage" (M-A1, one per
//     finished turn) and "turn refused" (M-G1, one per turn refused
//     before it ran, e.g. budget). Lines written before M-G1 carry
//     usage but no outcome, so those turns are counted as legacy /
//     unjudgeable rather than silently assumed passed.
//   - errors.log (M-F8 structured entries), categorised the same
//     way. It is NOT per-turn and has no turn correlation id, so it
//     is reported as its own table, never merged into turn rates.
//
// The report is aggregate-only by construction: counts, rates and
// date ranges. Chat ids and message text never leave this package.
package failstats

import (
	"bufio"
	"fmt"
	"io"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/irfan/orion/internal/errlog"
)

// Category is a first-error category: the first thing that went
// wrong in a turn (or the class of an error-log entry). Categories
// were grounded in the real logs first (M-G1 trace reading), not
// brainstormed: provider 402/429s, transcription failures, budget
// refusals, gate denials, max-steps, telegram transport blips,
// memory/context notices — including CategoryNoise, the info
// notices errors.log files as warnings (typed-memory backfill and
// context-window lines were 23 of the first 32 real entries).
type Category string

const (
	CategoryNone          Category = "none"          // clean turn
	CategoryProvider      Category = "provider"      // provider HTTP/auth/balance/rate-limit
	CategoryTool          Category = "tool"          // a tool call failed (turn may have recovered)
	CategoryTimeout       Category = "timeout"       // deadline / timeout
	CategoryTranscription Category = "transcription" // voice transcription failed
	CategoryParse         Category = "parse"         // malformed JSON/arguments/response
	CategoryBudget        Category = "budget"        // daily token budget refusal/abort
	CategoryGateDenied    Category = "gate_denied"   // permission gate denied every/any tool call
	CategoryMaxSteps      Category = "max_steps"     // step budget exhausted
	CategoryTransport     Category = "transport"     // telegram polling / network transport
	CategoryMemory        Category = "memory"        // memory store/selector/transcript failure
	CategoryNoise         Category = "noise"         // info notice filed as warn in errors.log
	CategoryCancelled     Category = "cancelled"     // user/turn cancelled: not a failure
	CategoryOther         Category = "other"
	CategoryUnknown       Category = "unknown" // legacy turn: no outcome was recorded
)

// Outcome is a turn's judged result.
type Outcome string

const (
	OutcomeOK      Outcome = "ok"
	OutcomeError   Outcome = "error"   // ran and failed
	OutcomeRefused Outcome = "refused" // never ran (budget, build failure, ...)
)

// ThinThreshold is the trace count below which rates are flagged
// thin: error analysis wants ~100 traces before categories stop
// changing, so anything under that says so in the report.
const ThinThreshold = 100

// TurnRecord is one parsed per-turn log line.
type TurnRecord struct {
	Time       time.Time
	ChatID     int64 // parsed for completeness; never printed
	Tokens     int
	Steps      int
	Latency    time.Duration
	HasLatency bool // false: no latency= tag — unknown, never a 0ms turn
	Model      string
	Provider   string
	HasOutcome bool // false for pre-M-G1 lines (unjudgeable)
	Outcome    Outcome
	Category   Category // first-error category; unknown when !HasOutcome
	ToolCalls  int
	ToolErrors int
	GateDenied int
	// M-H1 cost fields, parsed from the same line for
	// `orion stats cost` (internal/coststats). Prompt/Completion/
	// Cached/Source ride every M-A1+ line; SideTokens/
	// SubagentTokens/CacheReported are tagged only from M-H1 on,
	// so each carries a Has* presence flag — a historical line
	// without the tag is "unknown", never assumed zero (a
	// cached=0 with no cache_reported tag may mean the provider
	// never reported a split, not a 0% hit).
	Prompt           int
	Completion       int
	Cached           int
	Source           string // provider | estimated | mixed | unknown
	SideTokens       int
	HasSide          bool
	SubagentTokens   int
	HasSubagent      bool
	CacheReported    bool
	HasCacheReported bool
	CacheCovered     int
	HasCacheCovered  bool
	CachePrompt      int
	HasCachePrompt   bool
	// Turn-log instrumentation (token-cut sizing): history-window
	// fill at turn start (hist_tok, CountTokens estimate of the
	// repaired recent window actually sent), recall items
	// injected (recall, v1 + typed v2), revealed deferred tools
	// in the session set at turn end (revealed), model-visible
	// tool-result bytes this turn (tool_bytes sum, tool_max
	// largest single result), and results the registry cap
	// truncated (cap_hits). Tagged only from this writer on, so
	// each carries a Has* presence flag — a legacy line without
	// the tag is "unknown", never a measured zero.
	HistoryTokens         int
	HasHistoryTokens      bool
	RecallItems           int
	HasRecallItems        bool
	RevealedTools         int
	HasRevealedTools      bool
	ToolResultBytes       int
	HasToolResultBytes    bool
	ToolResultMaxBytes    int
	HasToolResultMaxBytes bool
	ToolCapHits           int
	HasToolCapHits        bool
	// Corrupt marks a usage line whose numeric fields were
	// present but unparsable or negative — not the writer's
	// shape. Cost aggregation excludes and counts it instead
	// of averaging in a fabricated zero. Failure judging
	// never passes it: a corrupt tool_errors=/gate_denied=
	// parses to 0, so an outcome=ok claim on such a line is
	// unverifiable exactly where it matters (slice 7).
	Corrupt bool
}

// MaxTurnFieldValue is the per-field sanity cap for numeric turn
// fields (M-H1 fix round 1, P2-3): 1e9 tokens in one turn is
// ~1000x the largest context window, so anything above it is
// corrupt input, not spend. Capping at parse keeps every
// downstream accumulator (totals, provider/shape sums) far from
// int64 wrap for any plausible log size — near-MaxInt64 values
// previously parsed and wrapped totals negative.
const MaxTurnFieldValue = 1_000_000_000

var (
	// turnLineRe is anchored to the real writer shape (logTurnUsage
	// / logTurnRefused behind the standard logger prefix): an
	// unanchored match counted a fake turn line embedded inside
	// another message (M-G1 fix round 1, P2-2). A journal export
	// must be trimmed to the daemon's own lines to be read.
	turnLineRe = regexp.MustCompile(`^(?:orion: )?(\d{4}/\d{2}/\d{2} \d{2}:\d{2}:\d{2}) app: chat (-?\d+): turn (usage|refused)\b(.*)$`)
	kvRe       = regexp.MustCompile(`(\w+)=(\S+)`)
)

// knownCategories is the closed set a log line may name. Category
// values come from log input and are printed in the report, so an
// unvalidated value is both a leak (crafted category=sk-<token>
// printed verbatim) and unbounded cardinality; anything outside
// the set falls back to CategoryOther (P2-2).
var knownCategories = map[Category]bool{
	CategoryNone: true, CategoryProvider: true, CategoryTool: true,
	CategoryTimeout: true, CategoryTranscription: true, CategoryParse: true,
	CategoryBudget: true, CategoryGateDenied: true, CategoryMaxSteps: true,
	CategoryTransport: true, CategoryMemory: true, CategoryNoise: true,
	CategoryCancelled: true, CategoryOther: true,
}

// validCategory validates a category read from a judged turn line
// and reconciles it with the claimed outcome. CategoryUnknown is
// legacy-only: a judged turn claiming it (or none on a
// failed/refused turn) is inconsistent input and counts as other,
// so every judged category is rated and rates sum. The mirror
// inconsistency — a non-none first_error on an outcome=ok turn —
// downgrades the outcome to error and keeps the category: the
// line records that something went wrong, so the judge believes
// the category over the ok claim rather than relabelling the
// failure away (gate-denial parity with D's tool-error rule).
func validCategory(raw string, outcome Outcome) (Category, Outcome) {
	c := Category(raw)
	if !knownCategories[c] {
		c = CategoryOther
	}
	if c == CategoryNone {
		if outcome != OutcomeOK {
			return CategoryOther, outcome
		}
		return c, outcome
	}
	if outcome == OutcomeOK {
		outcome = OutcomeError
	}
	return c, outcome
}

// ParseTurnLine parses one daemon-log line. ok is false for any
// line that is not a per-turn record.
func ParseTurnLine(line string) (TurnRecord, bool) {
	m := turnLineRe.FindStringSubmatch(line)
	if m == nil {
		return TurnRecord{}, false
	}
	rec := TurnRecord{Category: CategoryUnknown}
	if t, err := time.ParseInLocation("2006/01/02 15:04:05", m[1], time.Local); err == nil {
		rec.Time = t
	} else {
		// Regex-shaped but not a real calendar date
		// (2026/13/40 99:99:99): corrupt, and Time stays zero
		// so no year-0001 range reaches a report (P3-4).
		rec.Corrupt = true
	}
	rec.ChatID, _ = strconv.ParseInt(m[2], 10, 64)
	kv := map[string]string{}
	for _, pair := range kvRe.FindAllStringSubmatch(m[4], -1) {
		kv[pair[1]] = pair[2]
	}
	// Numeric fields: absent reads as zero (legacy lines), but a
	// present-yet-unparsable, negative, or above-cap value is
	// corrupt input, flagged for cost aggregation rather than
	// silently zeroed or wrapped (P2-3).
	num := func(key string) int {
		raw, ok := kv[key]
		if !ok {
			return 0
		}
		n, err := strconv.Atoi(raw)
		if err != nil || n < 0 || n > MaxTurnFieldValue {
			rec.Corrupt = true
			return 0
		}
		return n
	}
	rec.Tokens = num("tokens")
	rec.Steps = num("steps")
	if raw, ok := kv["latency"]; ok {
		// Present but unparsable/negative is corrupt, not a
		// silent 0ms turn; absent stays unknown (HasLatency
		// false) and is excluded from latency stats (P3-4).
		d, err := time.ParseDuration(raw)
		if err != nil || d < 0 {
			rec.Corrupt = true
		} else {
			rec.Latency, rec.HasLatency = d, true
		}
	}
	rec.Model = kv["model"]
	rec.Provider = kv["provider"]
	rec.ToolCalls = num("tools")
	rec.ToolErrors = num("tool_errors")
	rec.GateDenied = num("gate_denied")
	rec.Prompt = num("prompt")
	rec.Completion = num("completion")
	rec.Cached = num("cached")
	rec.Source = kv["source"]
	if _, ok := kv["side"]; ok {
		rec.HasSide = true
		rec.SideTokens = num("side")
	}
	if _, ok := kv["subagent"]; ok {
		rec.HasSubagent = true
		rec.SubagentTokens = num("subagent")
	}
	if _, ok := kv["hist_tok"]; ok {
		rec.HasHistoryTokens = true
		rec.HistoryTokens = num("hist_tok")
	}
	if _, ok := kv["recall"]; ok {
		rec.HasRecallItems = true
		rec.RecallItems = num("recall")
	}
	if _, ok := kv["revealed"]; ok {
		rec.HasRevealedTools = true
		rec.RevealedTools = num("revealed")
	}
	if _, ok := kv["tool_bytes"]; ok {
		rec.HasToolResultBytes = true
		rec.ToolResultBytes = num("tool_bytes")
	}
	if _, ok := kv["tool_max"]; ok {
		rec.HasToolResultMaxBytes = true
		rec.ToolResultMaxBytes = num("tool_max")
	}
	if _, ok := kv["cap_hits"]; ok {
		rec.HasToolCapHits = true
		rec.ToolCapHits = num("cap_hits")
	}
	if _, ok := kv["cache_covered"]; ok {
		rec.HasCacheCovered = true
		rec.CacheCovered = num("cache_covered")
	} else if _, ok := kv["cache_prompt"]; ok {
		// Earlier fork logs used cache_prompt for the same denominator.
		rec.HasCacheCovered = true
		rec.CacheCovered = num("cache_prompt")
	}
	if raw, ok := kv["cache_reported"]; ok {
		rec.HasCacheReported = true
		switch raw {
		case "1":
			rec.CacheReported = true
		case "0":
		default:
			rec.Corrupt = true
		}
	}
	if _, ok := kv["cache_prompt"]; ok {
		rec.HasCachePrompt = true
		rec.CachePrompt = num("cache_prompt")
		if rec.CachePrompt > rec.Prompt || rec.Cached > rec.CachePrompt || (rec.CachePrompt > 0 && !rec.CacheReported) {
			rec.Corrupt = true
		}
	}
	if rec.HasCacheCovered && (rec.CacheCovered > rec.Prompt || rec.Cached > rec.CacheCovered || (rec.CacheCovered > 0 && !rec.CacheReported)) {
		rec.Corrupt = true
	}
	switch m[3] {
	case "refused":
		if _, ok := kv["category"]; !ok {
			return TurnRecord{}, false // not the writer's shape
		}
		rec.HasOutcome = true
		rec.Outcome = OutcomeRefused
		rec.Category, _ = validCategory(kv["category"], OutcomeRefused)
	case "usage":
		if _, ok := kv["tokens"]; !ok {
			return TurnRecord{}, false // not the writer's shape
		}
		if o := Outcome(kv["outcome"]); o == OutcomeOK || o == OutcomeError {
			// D + gate-denial parity: tool_errors>0 or
			// gate_denied>0 is never ok, including on
			// historical lines written before OutcomeFor
			// consulted both counters — the record is
			// judged by what happened, not by the claim
			// the old writer made. validCategory applies
			// the same rule to a non-none first_error
			// claim with zero counters. Corrupt hardening
			// (slice 7) extends it to unreadable evidence:
			// a corrupt tool_errors=/gate_denied= parses
			// to 0, so ok on a corrupt line cannot prove
			// the counters were really zero — downgrade
			// rather than pass what cannot be verified.
			if o == OutcomeOK && (rec.ToolErrors > 0 || rec.GateDenied > 0 || rec.Corrupt) {
				o = OutcomeError
			}
			rec.HasOutcome = true
			if raw, ok := kv["first_error"]; ok {
				rec.Category, o = validCategory(raw, o)
				if rec.Category == CategoryOther && Category(raw) == CategoryNone {
					// first_error=none contradicted by a
					// positive counter: the counter names
					// the failure (tool / gate_denied)
					// instead of a bare other.
					if cat := FirstErrorCategory(nil, rec.ToolErrors, rec.GateDenied); cat != CategoryNone {
						rec.Category = cat
					}
				}
			} else if o == OutcomeOK {
				rec.Category = CategoryNone
			} else if cat := FirstErrorCategory(nil, rec.ToolErrors, rec.GateDenied); cat != CategoryNone {
				rec.Category = cat
			} else {
				rec.Category = CategoryOther
			}
			rec.Outcome = o
		}
	}
	return rec, true
}

// maxLogLineBytes bounds one daemon-log line ParseLog will parse.
// Turn lines are short; a longer line is some other payload.
const maxLogLineBytes = 1 << 20

// ParseLog reads a daemon log and returns every per-turn record in
// file order, plus the count of oversized lines skipped. A
// bufio.Scanner silently stopped at the first >1MiB line and
// dropped every turn after it; here the oversized line is skipped,
// counted (the caller surfaces it), and parsing continues.
func ParseLog(r io.Reader) (turns []TurnRecord, skippedOversized int) {
	br := bufio.NewReaderSize(r, 64<<10)
	for {
		line, oversized, err := readLogLine(br)
		if oversized {
			skippedOversized++
		} else if rec, ok := ParseTurnLine(line); ok {
			turns = append(turns, rec)
		}
		if err != nil {
			return turns, skippedOversized
		}
	}
}

// readLogLine reads one line, discarding (and flagging) a line
// longer than maxLogLineBytes instead of buffering it whole.
func readLogLine(br *bufio.Reader) (line string, oversized bool, err error) {
	var buf []byte
	for {
		chunk, rerr := br.ReadSlice('\n')
		if !oversized {
			if len(buf)+len(chunk) > maxLogLineBytes {
				oversized = true
				buf = nil
			} else {
				buf = append(buf, chunk...)
			}
		}
		switch rerr {
		case nil:
			return strings.TrimRight(string(buf), "\r\n"), oversized, nil
		case bufio.ErrBufferFull:
			continue
		default: // io.EOF or a read error: last partial line
			return strings.TrimRight(string(buf), "\r\n"), oversized, rerr
		}
	}
}

// CategorizeText classifies an error message (optionally with its
// errors.log component) into a first-error category. Rule order is
// the priority: the most specific, most actionable class wins, so
// a transcription 500 is transcription (not provider) and a
// provider deadline is timeout (not provider).
func CategorizeText(component, message string) Category {
	s := strings.ToLower(component + " " + message)
	switch {
	case strings.Contains(s, "transcription") || strings.Contains(s, "transcribe"):
		return CategoryTranscription
	case strings.Contains(s, "budget"):
		return CategoryBudget
	case strings.Contains(s, "max steps") || strings.Contains(s, "max_steps"):
		return CategoryMaxSteps
	case strings.Contains(s, "getupdates") || strings.Contains(s, "telegram poll") ||
		strings.Contains(s, "dial tcp") || strings.Contains(s, "connection refused"):
		return CategoryTransport
	case strings.Contains(s, "deadline") || strings.Contains(s, "timeout") || strings.Contains(s, "timed out"):
		return CategoryTimeout
	case isNoiseNotice(component, s):
		// Info notices the error log files as warnings: a typed
		// backfill summary and the context-window announcement
		// are not failures, and counting them as such would
		// drown every real category.
		return CategoryNoise
	case strings.Contains(s, "invalid json") || strings.Contains(s, "unmarshal") ||
		strings.Contains(s, "malformed") || strings.Contains(s, "parse"):
		return CategoryParse
	case strings.Contains(s, "provider") || strings.Contains(s, "status 4") ||
		strings.Contains(s, "status 5") || strings.Contains(s, "rate limit") ||
		strings.Contains(s, "insufficient balance"):
		// Bare "402"/"429" are deliberately NOT matched: they
		// occur inside chat ids and token counts (found in the
		// real log — two command lines classified provider).
		return CategoryProvider
	case strings.Contains(s, "memory") || strings.Contains(s, "transcript unavailable"):
		return CategoryMemory
	case strings.Contains(s, "cancelled") || strings.Contains(s, "canceled"):
		// A user-cancelled turn is not a failure; without its
		// own category it inflated the tool/failure rates.
		// (After timeout: "deadline exceeded" wins a mixed text;
		// gate approval-cancelled lands here too — it IS a
		// cancellation, and the typed gate count on the turn
		// line is the precise signal for denials.)
		return CategoryCancelled
	case isGateDenial(s):
		return CategoryGateDenied
	case strings.Contains(s, "tool "):
		return CategoryTool
	default:
		return CategoryOther
	}
}

var (
	// The exact success shapes the writers emit (app.go context
	// window announcement, memory_v2.go backfill summary),
	// anchored at the end: a failure that merely mentions the
	// window or carries created= must not be masked as noise.
	contextWindowNoticeRe = regexp.MustCompile(`window \d+ tokens \((?:detected via /models|static table fallback)\)$`)
	backfillSummaryRe     = regexp.MustCompile(`typed backfill created=\d+ skipped=\d+ duplicate=\d+ redacted=\d+ malformed=\d+$`)
)

func isNoiseNotice(component, s string) bool {
	if component == "context" && contextWindowNoticeRe.MatchString(s) {
		return true
	}
	return backfillSummaryRe.MatchString(s)
}

// isGateDenial matches phrases that mean the permission gate
// denied a call — the core log line ("denied by permission
// gate"), the model-facing result ("permission denied for
// tool"), and the gate's own reasons ("denied: ...", "denied by
// permission rule"). A bare "gate" substring categorised Discord
// gateway errors (and aggregate/delegate/investigate) as
// gate_denied (P2-1).
func isGateDenial(s string) bool {
	for _, phrase := range []string{
		"permission denied", "denied by permission", "permission gate",
		"gate denied", "gate denial", "denied:",
	} {
		if strings.Contains(s, phrase) {
			return true
		}
	}
	return false
}

// OutcomeFor judges a finished turn's outcome (D, extended to
// gate denials): a turn-level error is OutcomeError, and so is a
// turn that recovered and answered after tool errors or gate
// denials — tool_errors>0 or gate_denied>0 is NEVER outcome=ok.
// Judging a recovered failure "ok" (the old writer rule: ok
// whenever turnErr was nil) hid exactly the failures the
// baseline exists to count; first_error already named them
// (tool / gate_denied), so outcome and category now agree.
// Denials are deliberately excluded from the tool-error count,
// so gateDenied must be threaded in separately or a turn whose
// every call was denied still records ok.
func OutcomeFor(turnErr error, toolErrors, gateDenied int) Outcome {
	if turnErr != nil || toolErrors > 0 || gateDenied > 0 {
		return OutcomeError
	}
	return OutcomeOK
}

// FirstErrorCategory judges a finished turn: a turn-level error is
// the failure the user saw and outranks recovered tool errors;
// otherwise the first recovered failure (tool error, then gate
// denial) names the category; a clean turn is CategoryNone.
func FirstErrorCategory(turnErr error, toolErrors, gateDenied int) Category {
	if turnErr != nil {
		return CategorizeText("", turnErr.Error())
	}
	if toolErrors > 0 {
		return CategoryTool
	}
	if gateDenied > 0 {
		return CategoryGateDenied
	}
	return CategoryNone
}

// CategoryStat is one row of a category table.
type CategoryStat struct {
	Category Category
	Count    int
	Rate     float64 // share of the table's denominator; 0 when unrated
}

// Report is the aggregated failure baseline.
type Report struct {
	Turns     int // every per-turn record found
	Judged    int // records carrying an outcome (pass/fail known)
	Legacy    int // pre-M-G1 records: usage only, unjudgeable
	Passed    int // judged ok with no failure evidence (see Aggregate)
	Failed    int // judged error + refused, excluding cancelled
	Cancelled int // judged turns the user cancelled: not failures
	Thin      bool
	From      time.Time
	To        time.Time
	// Categories counts first-error categories over judged turns
	// (rates over Judged), plus the legacy unknown count unrated.
	Categories []CategoryStat
	// Error-log table (separate denominator: entries, not turns).
	ErrorEntries    int
	ErrorLevel      int
	WarnLevel       int
	Suppressed      int
	ErrorCategories []CategoryStat
	ErrorFrom       time.Time
	ErrorTo         time.Time
}

// Aggregate builds the report from parsed turns and error-log
// entries. Either slice may be empty; the report says so honestly
// instead of inventing a rate.
func Aggregate(turns []TurnRecord, errs []errlog.Entry) Report {
	rep := Report{Turns: len(turns)}
	counts := map[Category]int{}
	for _, t := range turns {
		if !t.Time.IsZero() {
			if rep.From.IsZero() || t.Time.Before(rep.From) {
				rep.From = t.Time
			}
			if t.Time.After(rep.To) {
				rep.To = t.Time
			}
		}
		if !t.HasOutcome {
			rep.Legacy++
			counts[CategoryUnknown]++
			continue
		}
		rep.Judged++
		cat := t.Category
		if !knownCategories[cat] {
			cat = CategoryOther // judged unknown/invalid: rated as other
		}
		switch {
		case cat == CategoryCancelled:
			rep.Cancelled++
		case t.Outcome == OutcomeOK && cat == CategoryNone && t.ToolErrors == 0 && t.GateDenied == 0 && !t.Corrupt:
			rep.Passed++
		default:
			// Judged by the evidence, not only the claim:
			// an ok outcome carrying a non-none category,
			// a positive tool_errors/gate_denied counter,
			// or corrupt (unreadable) fields is a failure
			// (D + gate parity + corrupt hardening),
			// counted Failed even if the record did not
			// come through ParseTurnLine's downgrade. A
			// corrupt record stays in the denominator as
			// Failed rather than vanishing from it.
			rep.Failed++
		}
		counts[cat]++
	}
	rep.Thin = rep.Judged < ThinThreshold
	rep.Categories = categoryStats(counts, rep.Judged, CategoryUnknown)

	rep.ErrorEntries = len(errs)
	ecounts := map[Category]int{}
	for _, e := range errs {
		if !e.Time.IsZero() {
			if rep.ErrorFrom.IsZero() || e.Time.Before(rep.ErrorFrom) {
				rep.ErrorFrom = e.Time
			}
			if e.Time.After(rep.ErrorTo) {
				rep.ErrorTo = e.Time
			}
		}
		switch e.Level {
		case "error":
			rep.ErrorLevel++
		case "warn":
			rep.WarnLevel++
		}
		rep.Suppressed += e.Suppressed
		ecounts[CategorizeText(e.Component, e.Message)]++
	}
	rep.ErrorCategories = categoryStats(ecounts, rep.ErrorEntries, "")
	return rep
}

// categoryStats sorts rows by count desc (name asc on ties) and
// rates them over denom, except the unrated category (legacy
// unknown: counted, never rated — its pass/fail is unknown).
func categoryStats(counts map[Category]int, denom int, unrated Category) []CategoryStat {
	stats := make([]CategoryStat, 0, len(counts))
	for cat, n := range counts {
		st := CategoryStat{Category: cat, Count: n}
		if denom > 0 && cat != unrated {
			st.Rate = float64(n) / float64(denom)
		}
		stats = append(stats, st)
	}
	sort.Slice(stats, func(i, j int) bool {
		if stats[i].Count != stats[j].Count {
			return stats[i].Count > stats[j].Count
		}
		return stats[i].Category < stats[j].Category
	})
	return stats
}

// Format writes the human report: sample size and date range
// first, the thin-data warning when it applies, then the
// first-error table and the separate error-log table.
func Format(w io.Writer, rep Report) {
	fmt.Fprintf(w, "Orion failure baseline (M-G1)\n")
	if rep.Turns == 0 {
		fmt.Fprintf(w, "turns: 0 turn records found — no per-turn log lines to judge yet\n")
	} else if rep.From.IsZero() {
		fmt.Fprintf(w, "turns: %d turn records (no valid timestamps)\n", rep.Turns)
	} else {
		fmt.Fprintf(w, "turns: %d turn records, %s .. %s\n",
			rep.Turns, rep.From.Format("2006-01-02 15:04"), rep.To.Format("2006-01-02 15:04"))
	}
	fmt.Fprintf(w, "judged: %d (pass %d, fail %d, cancelled %d), legacy unjudgeable: %d\n",
		rep.Judged, rep.Passed, rep.Failed, rep.Cancelled, rep.Legacy)
	if rep.Thin {
		fmt.Fprintf(w, "WARNING thin data: %d judged turns < %d target — rates are indicative, not a baseline yet\n",
			rep.Judged, ThinThreshold)
	}
	if decided := rep.Passed + rep.Failed; decided > 0 {
		// Cancelled turns are excluded: the user stopping a turn
		// is not the agent failing it.
		fmt.Fprintf(w, "pass rate: %.1f%% of decided turns (cancelled excluded)\n",
			100*float64(rep.Passed)/float64(decided))
	}
	fmt.Fprintf(w, "\nfirst-error categories (rate = share of judged turns):\n")
	writeTable(w, rep.Categories, rep.Judged)
	fmt.Fprintf(w, "\nerror log: %d entries (%d error, %d warn, %d suppressed repeats)",
		rep.ErrorEntries, rep.ErrorLevel, rep.WarnLevel, rep.Suppressed)
	if rep.ErrorEntries > 0 && !rep.ErrorFrom.IsZero() {
		fmt.Fprintf(w, ", %s .. %s", rep.ErrorFrom.Format("2006-01-02 15:04"), rep.ErrorTo.Format("2006-01-02 15:04"))
	}
	fmt.Fprintf(w, "\nerror-log categories (rate = share of entries; not per-turn):\n")
	writeTable(w, rep.ErrorCategories, rep.ErrorEntries)
}

func writeTable(w io.Writer, stats []CategoryStat, denom int) {
	if len(stats) == 0 {
		fmt.Fprintf(w, "  (none)\n")
		return
	}
	for _, st := range stats {
		if denom > 0 && st.Category != CategoryUnknown {
			fmt.Fprintf(w, "  %-14s %4d  %5.1f%%\n", st.Category, st.Count, 100*st.Rate)
		} else {
			fmt.Fprintf(w, "  %-14s %4d  (unrated)\n", st.Category, st.Count)
		}
	}
}
