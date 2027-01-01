package coststats

import (
	"bytes"
	"strings"
	"testing"

	"github.com/irfan/orion/internal/failstats"
)

func TestCachePromptCoverage(t *testing.T) {
	const line = "2026/01/01 12:00:00 app: chat 1: turn usage tokens=10000 provider=openrouter prompt=10000 cached=800 cache_reported=1 "
	for _, tags := range []string{"cache_prompt=1000", "cache_covered=1000", "cache_prompt=9000 cache_covered=1000", "cache_covered=1000 cache_prompt=9000"} {
		rec, ok := failstats.ParseTurnLine(line + tags)
		if !ok || rec.Corrupt {
			t.Fatalf("invalid fixture: %s", tags)
		}
		report := Aggregate([]failstats.TurnRecord{rec})
		stat := report.Providers[0]
		if stat.CacheHitRate == nil || *stat.CacheHitRate != 0.8 || stat.CachePromptTokens != 1000 || stat.PromptTokens != 10000 {
			t.Fatalf("%s: %+v", tags, stat)
		}
		var out bytes.Buffer
		Format(&out, report)
		if !strings.Contains(out.String(), "cache-hit 80.0% of reported prompt (coverage 10.0%)") {
			t.Fatal(out.String())
		}
	}
	for _, key := range []string{"cache_prompt", "cache_covered"} {
		for _, bad := range []string{"799", "10001", "oops", "-1"} {
			if r, ok := failstats.ParseTurnLine(line + key + "=" + bad); !ok || !r.Corrupt {
				t.Errorf("accepted %s=%q", key, bad)
			}
		}
	}
}
