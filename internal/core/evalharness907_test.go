// Semantic-routing eval harness (round 907, design901 +
// evalharness905). TEST-ONLY: zero production code, zero
// behaviour change. Owner rule: no hardcoded Bengali/Banglish
// phrasing intent slices — the provider understands language;
// the phrase corpus (eval-corpus903) is an EVAL set, never a
// routing table. This file is the recorded-mode scoring seam:
// given corpus rows and the first tool a provider call chose
// ("" = direct answer), it scores arm recall, disarm false-arm
// rate and tool_search-first detours per intent, and measures
// the revealed-bundle definition token bound. Live provider
// mode is NOT built here: it needs Atlas's ceiling/cost
// verdict (sticky-vs-union, token ceiling) first. A miss is
// fixed by bundle/steer/tool-description changes, never by
// adding a spelling.
package core

import (
	"encoding/csv"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"
	"testing"

	"github.com/irfan/orion/internal/model"
)

// evalRow907 is one corpus row (eval-corpus903.csv shape:
// phrase,expected,intent,family,language,source,var).
type evalRow907 struct {
	Phrase   string
	Expected string // "arm" or "disarm"
	Intent   string
	Language string
}

// evalBundle907 maps a corpus intent to the coarse domain
// bundle whose tools count as a correct first action
// (evalharness905 mapping, from the preReveal reveal sets on
// main; F18 removed the account/screenshot word steers, so
// those corpus rows now score the provider's own first action
// against the same bundle). ok=false means the row is excluded
// from routing
// score: chainIntent459 is an evidence gate, not routing.
func evalBundle907(intent string) (bundle []string, ok bool) {
	switch intent {
	case "appLaunchIntent582", "appInputIntent588",
		"winCloseIntent585", "winStateIntent587",
		"brightnessIntent894", "dlOpenIntent865",
		"computerUseIntent561":
		return []string{"launch", "ground", "input"}, true
	case "accountTaskIntent654", "browserIntent379":
		return []string{"browser"}, true
	case "mediaPlayIntent580", "mediaControlIntent581":
		return []string{"browser", "input", "ground", "launch"}, true
	case "screenshotIntent549":
		return []string{"screenshot"}, true
	case "weatherIntent663", "armWeather663":
		return []string{"web_search", "web_fetch"}, true
	default:
		return nil, false
	}
}

// parseEvalCorpus907 reads corpus CSV with a real CSV parser
// (phrases contain commas; naive splitting corrupts intents).
func parseEvalCorpus907(r io.Reader) ([]evalRow907, error) {
	recs, err := csv.NewReader(r).ReadAll()
	if err != nil {
		return nil, err
	}
	if len(recs) == 0 {
		return nil, fmt.Errorf("empty corpus")
	}
	head := recs[0]
	want := []string{"phrase", "expected", "intent", "family", "language", "source", "var"}
	if len(head) != len(want) {
		return nil, fmt.Errorf("corpus header %v, want %v", head, want)
	}
	for i := range want {
		if head[i] != want[i] {
			return nil, fmt.Errorf("corpus header %v, want %v", head, want)
		}
	}
	var rows []evalRow907
	for i, rec := range recs[1:] {
		if len(rec) != len(want) {
			return nil, fmt.Errorf("corpus row %d: %d fields, want %d", i+2, len(rec), len(want))
		}
		if rec[1] != "arm" && rec[1] != "disarm" {
			return nil, fmt.Errorf("corpus row %d: expected %q, want arm/disarm", i+2, rec[1])
		}
		rows = append(rows, evalRow907{
			Phrase: rec[0], Expected: rec[1],
			Intent: rec[2], Language: rec[4],
		})
	}
	return rows, nil
}

// stratifyEval907 caps rows per (intent, expected) keeping
// corpus order — the 905 iteration set (cap 20 -> 508 rows
// on corpus903; full corpus only pre-deletion per domain).
func stratifyEval907(rows []evalRow907, capPer int) []evalRow907 {
	seen := map[string]int{}
	var out []evalRow907
	for _, row := range rows {
		key := row.Intent + "\x00" + row.Expected
		if seen[key] >= capPer {
			continue
		}
		seen[key]++
		out = append(out, row)
	}
	return out
}

// evalScore907 is the recorded-mode result. ToolSearchFirst
// is the discovery detour the coarse reveal exists to remove:
// it is neither an arm hit nor a disarm false-arm.
type evalScore907 struct {
	ArmTotal, ArmHit      int
	DisarmTotal, FalseArm int
	ToolSearchFirst       int
	Excluded              int
	TotalTokens           int
	PerIntent             map[string]*evalScore907
}

// scoreEval907 scores parallel rows/outcomes. firstTools[i]
// is the first tool the provider chose for rows[i] ("" =
// direct answer); tokens[i] is that turn's ledger cost.
// Arm passes on a bundle tool, or on a direct answer for
// weather/info. Disarm passes when the first tool is not a
// bundle action (negation/how-to traps live here).
func scoreEval907(rows []evalRow907, firstTools []string, tokens []int) (*evalScore907, error) {
	if len(rows) != len(firstTools) || len(rows) != len(tokens) {
		return nil, fmt.Errorf("rows=%d firstTools=%d tokens=%d, want equal",
			len(rows), len(firstTools), len(tokens))
	}
	total := &evalScore907{PerIntent: map[string]*evalScore907{}}
	for i, row := range rows {
		per := total.PerIntent[row.Intent]
		if per == nil {
			per = &evalScore907{}
			total.PerIntent[row.Intent] = per
		}
		bundle, ok := evalBundle907(row.Intent)
		if !ok {
			total.Excluded++
			per.Excluded++
			continue
		}
		first := firstTools[i]
		inBundle := false
		for _, name := range bundle {
			if first == name {
				inBundle = true
			}
		}
		weather := row.Intent == "weatherIntent663" || row.Intent == "armWeather663"
		for _, s := range []*evalScore907{total, per} {
			s.TotalTokens += tokens[i]
			if first == "tool_search" {
				s.ToolSearchFirst++
			}
			if row.Expected == "arm" {
				s.ArmTotal++
				if inBundle || (weather && first == "") {
					s.ArmHit++
				}
			} else {
				s.DisarmTotal++
				if inBundle {
					s.FalseArm++
				}
			}
		}
	}
	return total, nil
}

func TestEvalHarness907Scoring(t *testing.T) {
	rows := []evalRow907{
		{Phrase: "p1", Expected: "arm", Intent: "mediaPlayIntent580"},
		{Phrase: "p2", Expected: "arm", Intent: "mediaPlayIntent580"},
		{Phrase: "p3", Expected: "disarm", Intent: "mediaPlayIntent580"},
		{Phrase: "p4", Expected: "disarm", Intent: "brightnessIntent894"},
		{Phrase: "p5", Expected: "arm", Intent: "weatherIntent663"},
		{Phrase: "p6", Expected: "arm", Intent: "chainIntent459"},
		{Phrase: "p7", Expected: "arm", Intent: "screenshotIntent549"},
	}
	first := []string{"browser", "tool_search", "", "input", "", "browser", "shell_exec"}
	tokens := []int{100, 200, 50, 80, 60, 999, 70}
	got, err := scoreEval907(rows, first, tokens)
	if err != nil {
		t.Fatal(err)
	}
	// Arm: media hit, media detour miss, weather direct-answer
	// hit, screenshot shell miss = 2/4. Disarm: media direct
	// pass, brightness input false-arm = 1/2 false. Chain row
	// excluded, its tokens not counted.
	if got.ArmTotal != 4 || got.ArmHit != 2 {
		t.Fatalf("arm = %d/%d, want 2/4", got.ArmHit, got.ArmTotal)
	}
	if got.DisarmTotal != 2 || got.FalseArm != 1 {
		t.Fatalf("false-arm = %d/%d, want 1/2", got.FalseArm, got.DisarmTotal)
	}
	if got.ToolSearchFirst != 1 || got.Excluded != 1 {
		t.Fatalf("detour=%d excluded=%d, want 1/1", got.ToolSearchFirst, got.Excluded)
	}
	if got.TotalTokens != 560 {
		t.Fatalf("tokens = %d, want 560 (excluded row uncounted)", got.TotalTokens)
	}
	if per := got.PerIntent["mediaPlayIntent580"]; per == nil || per.ArmHit != 1 || per.ToolSearchFirst != 1 {
		t.Fatalf("per-intent media = %+v, want ArmHit=1 detour=1", per)
	}
	if _, err := scoreEval907(rows, first[:1], tokens); err == nil {
		t.Fatal("mismatched lengths must error, not silently score")
	}
}

func TestEvalHarness907CorpusParseAndStratify(t *testing.T) {
	// Phrases with commas must survive parsing intact.
	src := "phrase,expected,intent,family,language,source,var\n" +
		"\"gaan chalao, please\",arm,mediaPlayIntent580,mediaplay580,banglish-heuristic,x_test.go,yes\n" +
		"how do I play a song?,disarm,mediaPlayIntent580,mediaplay580,en/other-latin,x_test.go,no\n"
	rows, err := parseEvalCorpus907(strings.NewReader(src))
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 || rows[0].Phrase != "gaan chalao, please" || rows[1].Expected != "disarm" {
		t.Fatalf("rows = %+v", rows)
	}
	var many []evalRow907
	for i := 0; i < 25; i++ {
		many = append(many, evalRow907{Expected: "arm", Intent: "mediaPlayIntent580"})
		many = append(many, evalRow907{Expected: "disarm", Intent: "mediaPlayIntent580"})
	}
	if got := stratifyEval907(many, 20); len(got) != 40 {
		t.Fatalf("stratified = %d rows, want 40 (20 arm + 20 disarm)", len(got))
	}
	if _, err := parseEvalCorpus907(strings.NewReader("a,b,c\n")); err == nil {
		t.Fatal("bad header must error")
	}
}

// TestEvalHarness907CorpusFile runs only when
// ORION_EVAL_CORPUS907 points at eval-corpus903.csv (it lives
// on staging notes, not main): every intent must map to a
// bundle or be the excluded chain gate — an unmapped intent
// is a harness gap, never a silent pass.
func TestEvalHarness907CorpusFile(t *testing.T) {
	path := os.Getenv("ORION_EVAL_CORPUS907")
	if path == "" {
		t.Skip("ORION_EVAL_CORPUS907 unset; corpus lives on staging notes")
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	rows, err := parseEvalCorpus907(f)
	if err != nil {
		t.Fatal(err)
	}
	arm, disarm := 0, 0
	intents := map[string]int{}
	for _, row := range rows {
		intents[row.Intent]++
		if row.Expected == "arm" {
			arm++
		} else {
			disarm++
		}
		if _, ok := evalBundle907(row.Intent); !ok && row.Intent != "chainIntent459" {
			t.Fatalf("unmapped corpus intent %q (%d rows)", row.Intent, intents[row.Intent])
		}
	}
	names := make([]string, 0, len(intents))
	for name := range intents {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		t.Logf("intent %-24s rows=%d", name, intents[name])
	}
	t.Logf("corpus rows=%d arm=%d disarm=%d stratified20=%d",
		len(rows), arm, disarm, len(stratifyEval907(rows, 20)))
	if len(rows) != 1089 || arm != 390 || disarm != 699 {
		t.Fatalf("corpus = %d rows arm=%d disarm=%d, want 1089/390/699 (903)",
			len(rows), arm, disarm)
	}
}

// TestEvalHarness907BundleTokenBound measures the definition
// cost (CountTokens over JSON, the ledger's own estimator) of
// revealing each coarse bundle and their union. Atlas sets
// the ceiling; this pins the measurement and a blow-up guard
// (902 measured union-5 at 7473 CT/step incl. base).
func TestEvalHarness907BundleTokenBound(t *testing.T) {
	defTokens := func(a *Agent) int {
		raw, err := json.Marshal(a.toolDefinitions())
		if err != nil {
			t.Fatal(err)
		}
		return model.CountTokens(string(raw))
	}
	base := defTokens(deferralTestAgent(t))
	bundles := map[string][]string{
		"desktop":    {"launch", "ground", "input"},
		"browser":    {"browser"},
		"media":      {"browser", "input", "ground", "launch"},
		"screenshot": {"screenshot"},
		"weather":    {"web_search", "web_fetch"},
	}
	var union []string
	seen := map[string]bool{}
	for _, names := range bundles {
		for _, name := range names {
			if !seen[name] {
				seen[name] = true
				union = append(union, name)
			}
		}
	}
	names := make([]string, 0, len(bundles))
	for name := range bundles {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		a := deferralTestAgent(t)
		a.revealTools(bundles[name])
		got := defTokens(a)
		t.Logf("bundle %-10s defs=%d CT delta=%+d", name, got, got-base)
		if name == "weather" && got != base {
			t.Fatalf("weather bundle is core tools: defs=%d, want base=%d", got, base)
		}
		if name != "weather" && got <= base {
			t.Fatalf("bundle %s reveal added no definition cost: %d <= base %d", name, got, base)
		}
	}
	a := deferralTestAgent(t)
	a.revealTools(union)
	unionCT := defTokens(a)
	t.Logf("base=%d CT union=%d CT delta=%+d tools=%v", base, unionCT, unionCT-base, union)
	if unionCT > 9000 {
		t.Fatalf("union definitions = %d CT, blow-up guard 9000 (902: 7473)", unionCT)
	}
	if len(a.RevealedTools()) > maxRevealedTools {
		t.Fatalf("revealed %d exceeds cap %d", len(a.RevealedTools()), maxRevealedTools)
	}
}
