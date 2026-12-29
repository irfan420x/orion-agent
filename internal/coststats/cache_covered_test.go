package coststats

import (
	"testing"

	"github.com/irfan/orion/internal/failstats"
)

// F5: denominator is covered prompt, not total prompt. Mixed
// known 1000 (800 cached) + unknown 9000 in one turn reads 80%,
// and zero coverage is unknown (nil), never measured 0%.
func TestCacheHitRateCoveredDenominator(t *testing.T) {
	mixed := turn(10500, 10000, 800, 2, "custom", "auto")
	mixed.CacheReported, mixed.HasCacheReported = true, true
	mixed.CacheCovered, mixed.HasCacheCovered = 1000, true
	rep := Aggregate([]failstats.TurnRecord{mixed})
	if len(rep.Providers) != 1 || rep.Providers[0].CacheHitRate == nil || *rep.Providers[0].CacheHitRate != 0.8 {
		t.Fatalf("mixed covered rate = %+v, want 0.8", rep.Providers)
	}
	zero := turn(9500, 9000, 0, 2, "custom", "auto")
	zero.CacheReported, zero.HasCacheReported = true, true
	zero.CacheCovered, zero.HasCacheCovered = 0, true
	rep = Aggregate([]failstats.TurnRecord{zero})
	if len(rep.Providers) != 1 || rep.Providers[0].CacheHitRate != nil {
		t.Fatalf("zero-covered rate = %+v, want nil (unknown)", rep.Providers)
	}
}
