package cost

// pricecap627: the remote price catalog is untrusted data. A finite
// but absurd per-token price ("1e290") passed parsePerToken and was
// stored as a known rate, so /usage printed hundreds of digits and
// the model-switch warning formatted a meaningless ratio; "1e300"
// overflowed the per-million conversion to +Inf yet still stored
// ok=true. Absurd must be unknown, like the dynamic -1 sentinel.

import (
	"context"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/irfan/orion/internal/model"
)

func TestPriceCap627AbsurdCatalogPriceUnknown(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"data":[
			{"id":"vendor/huge","pricing":{"prompt":"1e290","completion":"0.000004"}},
			{"id":"vendor/overflow","pricing":{"prompt":"1e300","completion":"0.000004"}},
			{"id":"vendor/over-cap","pricing":{"prompt":"0.100001","completion":"0.000004"}},
			{"id":"vendor/at-cap","pricing":{"prompt":"0.1","completion":"0.1"}},
			{"id":"vendor/pricey-legit","pricing":{"prompt":"0.000075","completion":"0.0003"}}
		]}`)
	}))
	defer srv.Close()
	live, err := FetchOpenRouterTable(context.Background(), srv.Client(), srv.URL,
		time.Date(2026, 12, 19, 0, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatalf("FetchOpenRouterTable: %v", err)
	}
	for _, m := range []string{"vendor/huge", "vendor/overflow", "vendor/over-cap"} {
		if pr, ok := live.PriceFor("openrouter", m); ok {
			t.Errorf("PriceFor(%q) = %+v known, want unknown (absurd catalog price)", m, pr)
		}
	}
	// Boundary and legitimately pricey rates stay known.
	if pr, ok := live.PriceFor("openrouter", "vendor/at-cap"); !ok || pr.InputPerMillion != 100_000 {
		t.Errorf("at-cap price = %+v, %v; want $100000/M known", pr, ok)
	}
	if pr, ok := live.PriceFor("openrouter", "vendor/pricey-legit"); !ok || pr.OutputPerMillion != 300 {
		t.Errorf("pricey-legit = %+v, %v; want $300/M out known", pr, ok)
	}
}

func TestPriceCap627FormatUSDNonFiniteUnknown(t *testing.T) {
	for _, v := range []float64{math.NaN(), math.Inf(1), math.Inf(-1)} {
		if got := FormatUSD(v); got != "unknown" {
			t.Errorf("FormatUSD(%v) = %q, want %q (never $NaN/$+Inf/$0)", v, got, "unknown")
		}
	}
	if got := FormatUSD(12.345); got != "$12.35" {
		t.Errorf("FormatUSD(12.345) = %q, want $12.35", got)
	}
}

func TestPriceCap627EstimateOverflowUnknown(t *testing.T) {
	tbl := &Table{entries: map[string]map[string]Price{}}
	tbl.setEntry("p", "m", Price{InputPerMillion: 1e308, OutputPerMillion: 1e308}, "2026-12-19")
	if usd, ok := tbl.Estimate("p", "m",
		model.Usage{PromptTokens: 10_000_000, CompletionTokens: 10_000_000, TotalTokens: 20_000_000}, 0); ok {
		t.Errorf("Estimate overflow = %v known, want unknown", usd)
	}
}
