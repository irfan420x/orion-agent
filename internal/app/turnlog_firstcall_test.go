package app

// Token-remainder slice A journal tags: fc_* appended after
// bytes_saved= (existing prefix byte-identical), footer unchanged.
// Absent first call omits the tags; an unreported serving model
// renders fc_model=unreported, never the configured name.

import (
	"bytes"
	"log"
	"strings"
	"testing"
	"time"

	"github.com/irfan/orion/internal/core"
)

func TestTurnUsageLogCarriesFirstCallTags(t *testing.T) {
	var logBuf bytes.Buffer
	a := &App{Logger: log.New(&logBuf, "orion: ", 0)}
	stats := &core.TurnStats{
		Provider: "p", Model: "m", Tokens: 3000, PromptTokens: 3000,
		Steps: 2, Duration: time.Second, UsageSource: "provider",
		FirstCall: core.FirstCallStats{
			Present: true, PromptTokens: 1000, CacheHitTokens: 400,
			CacheReported: true, HistoryTokens: 120,
			Provider: "or-free", Model: "vendor/model-x",
		},
	}
	a.logTurnUsage(7, stats, nil)
	line := logBuf.String()
	want := "bytes_saved=0 cache_covered=0 fc_prompt=1000 fc_cached=400 fc_cache_reported=1" +
		" fc_hist_tok=120 fc_provider=or-free fc_model=vendor/model-x"
	if !strings.Contains(line, want) {
		t.Errorf("log missing %q; log:\n%s", want, line)
	}

	// Unreported model + unreported cache split.
	logBuf.Reset()
	stats.FirstCall.Model = ""
	stats.FirstCall.CacheReported = false
	stats.FirstCall.CacheHitTokens = 0
	a.logTurnUsage(7, stats, nil)
	if !strings.Contains(logBuf.String(), "fc_cache_reported=0") ||
		!strings.Contains(logBuf.String(), "fc_model=unreported") {
		t.Errorf("unreported rendering wrong; log:\n%s", logBuf.String())
	}

	// No first call: no fc tags at all.
	logBuf.Reset()
	stats.FirstCall = core.FirstCallStats{}
	a.logTurnUsage(7, stats, nil)
	if strings.Contains(logBuf.String(), "fc_") {
		t.Errorf("absent first call must omit fc tags; log:\n%s", logBuf.String())
	}
}
