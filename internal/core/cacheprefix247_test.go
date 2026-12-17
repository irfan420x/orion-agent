package core

// Round 247 cache-prefix: history eviction must be chunked, not
// sliding. A provider prompt cache matches the longest common
// prefix; when trim/window selection drops exactly the new
// content's worth from the front on every call, message[1]
// changes every call and the match stops at the system prompt
// (measured: 4.5k hit / 76k prompt, probe in root-cause note
// muse-notes/cacheprefix-247-rootcause.md). Chunked eviction
// pins the front while content append-grows, so consecutive
// requests are append-only and the whole prefix can hit.

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/irfan/orion/internal/model"
)

// cacheUnit is one tool-heavy turn unit of roughly approxTokens.
func cacheUnit(id, approxTokens int) []model.Message {
	body := strings.Repeat(fmt.Sprintf("unit-%04d ", id), approxTokens*4/10+1)
	return []model.Message{
		{Role: "user", Content: fmt.Sprintf("question %d", id)},
		{Role: "assistant", ToolCalls: []model.ToolCall{{ID: fmt.Sprintf("c%d", id), Name: "shell_exec", Arguments: "{}"}}},
		{Role: "tool", ToolCallID: fmt.Sprintf("c%d", id), Content: body},
		{Role: "assistant", Content: fmt.Sprintf("answer %d", id)},
	}
}

func requestJSON(t *testing.T, msgs []model.Message) string {
	t.Helper()
	b, err := json.Marshal(msgs)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func commonPrefixBytes(a, b string) int {
	n := 0
	for n < len(a) && n < len(b) && a[n] == b[n] {
		n++
	}
	return n
}

// In-turn regime: once over budget, consecutive steps must be
// append-only (front pinned) for several steps, not slide.
func TestTrimChunkedEvictionKeepsFrontStableAcrossSteps(t *testing.T) {
	const budget = 20000
	msgs := []model.Message{{Role: "system", Content: strings.Repeat("system rules. ", 400)}}
	for i := 0; i < 20; i++ {
		msgs = append(msgs, cacheUnit(i, 1000)...)
	}
	msgs = append(msgs, model.Message{Role: "user", Content: "big task"})

	// Block = budget/4 = 5000 tokens of growth per front move:
	// over 3 appended units the front may move at most once
	// (sliding eviction moves it every step), and on pinned
	// steps the request is append-only byte for byte.
	prev, front, changes := "", "", 0
	for step := 0; step < 4; step++ {
		trimmed, _ := trimHistoryToBudget(msgs, budget)
		if totalTokens(trimmed) > budget {
			t.Fatalf("step %d: trimmed %d tokens over budget %d", step, totalTokens(trimmed), budget)
		}
		assertPairingIntact(t, trimmed)
		js := requestJSON(t, trimmed)
		if step > 0 && trimmed[1].Content != front {
			changes++
		} else if step > 0 {
			if cp := commonPrefixBytes(prev, js); cp < len(prev)-1 {
				t.Fatalf("step %d: pinned front but common prefix %d of %d prev bytes, want append-only", step, cp, len(prev))
			}
		}
		front = trimmed[1].Content
		prev = js
		msgs = append(msgs, cacheUnit(200+step, 1000)...)
	}
	if changes > 1 {
		t.Fatalf("history front moved %d times in 3 steps, want chunked (<=1); sliding breaks the cache prefix at the first history message", changes)
	}
}

// Across-turn regime: the recent window's front must not move
// every turn once the window is full.
func TestSelectRecentWindowFrontStableAcrossTurns(t *testing.T) {
	const budget = 8192
	var hist []model.Message
	for i := 0; i < 20; i++ {
		hist = append(hist, cacheUnit(i, 1500)...)
	}
	front, changes := "", 0
	for turn := 0; turn < 7; turn++ {
		win := selectRecentWindow(hist, budget)
		if windowTokens(win) > budget {
			t.Fatalf("turn %d: window %d tokens over budget %d", turn, windowTokens(win), budget)
		}
		if _, repaired := repairHistory(win); repaired != 0 {
			t.Fatalf("turn %d: window needs repair (%d)", turn, repaired)
		}
		if win[len(win)-1].Content != hist[len(hist)-1].Content {
			t.Fatalf("turn %d: window lost newest message", turn)
		}
		if turn > 0 && win[0].Content != front {
			changes++
		}
		front = win[0].Content
		hist = append(hist, cacheUnit(100+turn, 1500)...)
	}
	// Block-quantized front: ~1 move per budget/2 of new history
	// (4096 tok / 1500-tok units), so at most 3 moves in 6 turns.
	// Sliding eviction moves all 6.
	if changes > 3 {
		t.Fatalf("window front moved %d times in 6 turns, want chunked (<=3)", changes)
	}
}

// Count-ceiling leg: tiny messages, 40-message cap binding.
func TestSelectRecentWindowCountFrontStable(t *testing.T) {
	var hist []model.Message
	for i := 0; i < 100; i++ {
		hist = append(hist, model.Message{Role: "user", Content: fmt.Sprintf("hi %d", i)})
	}
	front, changes := "", 0
	for turn := 0; turn < 9; turn++ {
		win := selectRecentWindow(hist, 8192)
		if len(win) > maxRecentMessages {
			t.Fatalf("turn %d: window %d msgs over ceiling %d", turn, len(win), maxRecentMessages)
		}
		if turn > 0 && win[0].Content != front {
			changes++
		}
		front = win[0].Content
		hist = append(hist, model.Message{Role: "user", Content: fmt.Sprintf("hi %d", 100+turn)})
	}
	if changes > 2 {
		t.Fatalf("count-capped window front moved %d times in 8 turns, want chunked (<=2)", changes)
	}
}

// Innocent leg: under budget, both paths byte-identical to input.
func TestCachePrefixUnderBudgetUnchanged(t *testing.T) {
	msgs := []model.Message{{Role: "system", Content: "sys"}}
	for i := 0; i < 3; i++ {
		msgs = append(msgs, cacheUnit(i, 500)...)
	}
	trimmed, stats := trimHistoryToBudget(msgs, 65536)
	if stats.dropped != 0 || stats.truncated != 0 || requestJSON(t, trimmed) != requestJSON(t, msgs) {
		t.Fatalf("under-budget trim changed request: %+v", stats)
	}
	win := selectRecentWindow(msgs[1:], 8192)
	if requestJSON(t, win) != requestJSON(t, msgs[1:]) {
		t.Fatal("under-budget window changed history")
	}
}

// Pinned front under a FIFO-capped store: retained history is
// capped (memory.MaxMessages), so once full, every turn drops
// the oldest messages from the store itself. The pinned window
// front must still not slide turn to turn.
func TestPinnedWindowFrontStableUnderFIFOCap(t *testing.T) {
	const budget = 8192
	const storeCap = 60 // messages; stands in for memory.MaxMessages
	a := &Agent{}
	var hist []model.Message
	for i := 0; i < 20; i++ {
		hist = append(hist, cacheUnit(i, 1500)...)
	}
	front, changes := "", 0
	for turn := 0; turn < 9; turn++ {
		if len(hist) > storeCap {
			hist = append([]model.Message(nil), hist[len(hist)-storeCap:]...)
		}
		win := a.selectRecentWindowPinned(hist, budget)
		if windowTokens(win) > budget {
			t.Fatalf("turn %d: window %d tokens over budget %d", turn, windowTokens(win), budget)
		}
		if _, repaired := repairHistory(win); repaired != 0 {
			t.Fatalf("turn %d: window needs repair (%d)", turn, repaired)
		}
		if win[len(win)-1].Content != hist[len(hist)-1].Content {
			t.Fatalf("turn %d: window lost newest message", turn)
		}
		if turn > 0 && win[0].Content != front {
			changes++
		}
		front = win[0].Content
		hist = append(hist, cacheUnit(100+turn, 1500)...)
	}
	if changes > 3 {
		t.Fatalf("pinned window front moved %d times in 8 turns under FIFO cap, want chunked (<=3)", changes)
	}
}

// Pin lost (compaction/session boundary replaced history):
// fall back to the stateless window, then pin again.
func TestPinnedWindowFallsBackWhenPinAbsent(t *testing.T) {
	a := &Agent{}
	var hist []model.Message
	for i := 0; i < 10; i++ {
		hist = append(hist, cacheUnit(i, 1500)...)
	}
	win1 := a.selectRecentWindowPinned(hist, 8192)
	if len(win1) == 0 || len(a.windowPin) == 0 {
		t.Fatal("first selection did not pin")
	}
	// History replaced wholesale (compaction summary + new turns).
	var hist2 []model.Message
	hist2 = append(hist2, model.Message{Role: "system", Content: "summary of earlier conversation"})
	for i := 0; i < 3; i++ {
		hist2 = append(hist2, cacheUnit(500+i, 1000)...)
	}
	win2 := a.selectRecentWindowPinned(hist2, 8192)
	if len(win2) == 0 || win2[len(win2)-1].Content != hist2[len(hist2)-1].Content {
		t.Fatalf("fallback window wrong: %d msgs", len(win2))
	}
	if a.windowPin[0].Content != win2[0].Content {
		t.Fatal("fallback did not re-pin to the new front")
	}
	// And the new pin holds next turn.
	hist2 = append(hist2, cacheUnit(600, 1000)...)
	win3 := a.selectRecentWindowPinned(hist2, 8192)
	if win3[0].Content != win2[0].Content {
		t.Fatalf("re-pinned front slid: %q -> %q", win2[0].Content, win3[0].Content)
	}
}
