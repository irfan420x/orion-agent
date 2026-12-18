package core

import (
	"strings"
	"testing"

	"github.com/irfan/orion/internal/model"
)

// r452 (Atlas f1b7591b repeat FAIL: about:blank, provider 400,
// title NOT verified): deterministic delivery must surface the
// verified Title header even when (a) the real chain result head
// pushes Title past the 400-rune evidence cap, and (b) a later
// about:blank result supersedes the title-bearing one.

const chainResult452 = "Browser session (bidi): navigated to https://duckduckgo.com/; typed into <textarea> textarea[name=q]. Readback verified 11/11 chars. (default selector textarea[name=q]); clicked <input> Search (input[type=submit]). Landed on https://duckduckgo.com (origin verified).\n" +
	"Page: https://duckduckgo.com/?q=orion+agent\n" +
	"Origin: https://duckduckgo.com (pass exactly this as expect_origin when clicking/typing/scrolling below)\n" +
	"Title: orion agent at DuckDuckGo\n\nresults text"

const blankResult452 = "Browser session (bidi) snapshot:\nPage: about:blank\nOrigin: about:blank (pass exactly this as expect_origin when clicking/typing/scrolling below)\n\n[no visible text]"

func TestRepeat452TitleSurvivesChainHeadCap(t *testing.T) {
	if idx := strings.Index(chainResult452, "Title:"); idx < 400 {
		t.Fatalf("fixture wrong: Title at rune %d, want past 400 cap", len([]rune(chainResult452[:idx])))
	}
	perr := &ProviderStepError{Messages: []model.Message{
		{Role: "user", Content: "search orion agent on duckduckgo, tell me the title"},
		{Role: "assistant", Content: "Searching now."},
		{Role: "tool", Content: chainResult452},
	}}
	if s := perr.PartialSummary(); !strings.Contains(s, "Title: orion agent at DuckDuckGo") {
		t.Fatalf("PartialSummary = %q, want Title delivered past head cap", s)
	}
}

func TestRepeat452LaterBlankDoesNotSupersedeTitle(t *testing.T) {
	perr := &ProviderStepError{Messages: []model.Message{
		{Role: "user", Content: "search orion agent on duckduckgo, tell me the title"},
		{Role: "tool", Content: chainResult452},
		{Role: "tool", Content: blankResult452},
	}}
	if s := perr.PartialSummary(); !strings.Contains(s, "Title: orion agent at DuckDuckGo") {
		t.Fatalf("PartialSummary = %q, want earlier verified Title kept over later blank", s)
	}
}

func TestRepeat452SharedPartialSummaryKeepsTitle(t *testing.T) {
	msgs := []model.Message{
		{Role: "user", Content: "search orion agent"},
		{Role: "assistant", Content: "Searching now."},
		{Role: "tool", Content: chainResult452},
		{Role: "tool", Content: blankResult452},
	}
	if s := partialSummary(msgs); !strings.Contains(s, "Title: orion agent at DuckDuckGo") {
		t.Fatalf("partialSummary = %q, want Title kept (ceiling/max-steps class)", s)
	}
}

func TestRepeat452BlankOnlyStaysHonest(t *testing.T) {
	perr := &ProviderStepError{Messages: []model.Message{
		{Role: "user", Content: "search orion agent"},
		{Role: "tool", Content: blankResult452},
	}}
	s := perr.PartialSummary()
	if strings.Contains(s, "DuckDuckGo") && !strings.Contains(s, "about:blank") {
		t.Fatalf("PartialSummary = %q, fabricated title from blank", s)
	}
	if !strings.Contains(s, "about:blank") {
		t.Fatalf("PartialSummary = %q, want honest blank evidence", s)
	}
}
