package core

// Fix round 1 regression tests (binding review FAIL on fa6f486):
// P1-1 persist path traversal via model-controlled tool name,
// P2-1 unbounded tool name in budget notice/error/log, P2-2
// fail-loop guard inside one parallel wave, P2-3 siblings after
// the guard trips, P2-4 retention + symlinked store dir.
//
// Semantics decided for P2-2/P2-3 (serial equivalence): a wave
// never contains more identical calls than the guard's remaining
// allowance (maxIdenticalFailures minus failures already recorded
// this turn), so intra-wave failures are recorded before further
// identical calls are decided — exactly as if the model had sent
// them in successive steps. Identical calls that succeed are
// never refused. Once the guard trips, every remaining call in
// the batch (same wave or later waves) gets a refusal result
// without executing; calls before the refused repeat keep their
// normal execution. Linkage is preserved for every call.

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/irfan/orion/internal/model"
)

func fix1State(storeDir string) *toolTurnState {
	return &toolTurnState{
		stepBudget: 1024,
		turnBudget: 4096,
		storeDir:   storeDir,
		failures:   map[string]int{},
		lastFail:   map[string]string{},
	}
}

// P1-1: a model-controlled tool name containing path separators
// or dot-dot must never write outside the store dir (the review
// proved a .txt overwrite outside tool-results/).
func TestPersistToolNameTraversalContained(t *testing.T) {
	for _, name := range []string{
		"../../evil",
		"../evil",
		"/tmp/evil",
		`..\..\evil`,
		"a/b/c",
		"..",
		".hidden",
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			store := filepath.Join(dir, "tool-results")
			s := fix1State(store)
			admitted, truncated := s.admit(name, strings.Repeat("x", 5000))
			if !truncated {
				t.Fatalf("admit(%q) not truncated", name)
			}
			// Nothing outside the store.
			entries, err := os.ReadDir(dir)
			if err != nil {
				t.Fatal(err)
			}
			for _, e := range entries {
				if e.Name() != "tool-results" {
					t.Errorf("persist(%q) wrote %q outside the store dir", name, e.Name())
				}
			}
			stored, err := os.ReadDir(store)
			if err != nil {
				t.Fatalf("ReadDir store: %v (admitted %q)", err, admitted)
			}
			if len(stored) != 1 {
				t.Fatalf("stored files = %d, want 1", len(stored))
			}
			fn := stored[0].Name()
			if strings.ContainsRune(fn, filepath.Separator) || strings.Contains(fn, "..") {
				t.Errorf("stored filename %q is not a plain contained name", fn)
			}
			b, err := os.ReadFile(filepath.Join(store, fn))
			if err != nil || len(b) != 5000 {
				t.Errorf("stored content len = %d err = %v, want full 5000", len(b), err)
			}
			if !strings.Contains(admitted, filepath.Join(store, fn)) {
				t.Errorf("notice does not name the contained path: %.300q", admitted)
			}
		})
	}
}

// P2-1: a 100k tool name must not blow the admitted bound via
// the budget notice, the persist-failure log, or FailLoopError.
func TestBudgetNoticeBoundsHugeToolName(t *testing.T) {
	huge := strings.Repeat("n", 100000)
	dir := t.TempDir()
	s := fix1State(filepath.Join(dir, "tool-results"))
	admitted, _ := s.admit(huge, strings.Repeat("x", 5000))
	if len(admitted) > 1024+512 {
		t.Errorf("admitted = %d bytes with 100k tool name, want <= %d", len(admitted), 1024+512)
	}
	if strings.Contains(admitted, strings.Repeat("n", 1000)) {
		t.Errorf("admitted echoes the unbounded tool name")
	}

	// Persist-failure log line is bounded too.
	blocker := filepath.Join(dir, "blocker")
	if err := os.WriteFile(blocker, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	var logLine string
	s2 := fix1State(blocker)
	s2.logf = func(format string, args ...any) { logLine = fmt.Sprintf(format, args...) }
	s2.admit(huge, strings.Repeat("x", 5000))
	if len(logLine) > 512 {
		t.Errorf("persist-failure log = %d bytes, want bounded", len(logLine))
	}

	// FailLoopError tool name and message are bounded.
	s3 := fix1State("")
	s3.recordOutcome(huge, `{"x":1}`, true, true, "boom")
	s3.recordOutcome(huge, `{"x":1}`, true, true, "boom")
	loopErr := s3.checkRepeat(huge, `{"x":1}`)
	if loopErr == nil {
		t.Fatal("checkRepeat did not trip after two identical failures")
	}
	if len(loopErr.Tool) > 128 {
		t.Errorf("FailLoopError.Tool = %d bytes, want bounded", len(loopErr.Tool))
	}
	if len(loopErr.Error()) > 1024 {
		t.Errorf("FailLoopError.Error() = %d bytes, want bounded", len(loopErr.Error()))
	}
}

// P2-2: eight identical failing calls in ONE parallel wave must
// not execute eight times: two executions, then refusal results,
// turn stopped with FailLoopError, linkage for all eight.
func TestFailLoopGuardIntraWaveIdenticalFailures(t *testing.T) {
	tool := &flakyTool{}
	var calls []model.ToolCall
	for i := 1; i <= 8; i++ {
		calls = append(calls, model.ToolCall{
			ID: fmt.Sprintf("c%d", i), Name: "process_list", Arguments: `{"fail":true,"x":1}`,
		})
	}
	a, mem, _ := budgetTestAgent(t, scriptedBatchProvider(batchResponse(calls...)), tool)
	_, err := a.Run(context.Background(), "do it eight times")
	var loopErr *FailLoopError
	if !errors.As(err, &loopErr) {
		t.Fatalf("err = %v, want *FailLoopError", err)
	}
	if got := tool.calls.Load(); got != 2 {
		t.Errorf("tool executed %d times, want exactly 2", got)
	}
	results := toolResults(mem)
	if len(results) != 8 {
		t.Fatalf("tool results = %d, want 8 (linkage preserved)", len(results))
	}
	for i, r := range results {
		if r.ToolCallID != fmt.Sprintf("c%d", i+1) {
			t.Errorf("result %d ToolCallID = %q, want c%d", i, r.ToolCallID, i+1)
		}
	}
	if !strings.Contains(results[2].Content, "was not executed") {
		t.Errorf("third result is not a refusal: %q", results[2].Content)
	}
	for i := 3; i < 8; i++ {
		if !strings.Contains(results[i].Content, "was not executed") {
			t.Errorf("result %d after guard trip is not a refusal: %q", i, results[i].Content)
		}
	}
}

// P2-2 semantics pin: identical calls that SUCCEED in one wave
// are not a fail loop and all execute (success resets, serial
// equivalence).
func TestFailLoopGuardIntraWaveIdenticalSuccessesExecute(t *testing.T) {
	tool := &flakyTool{}
	var calls []model.ToolCall
	for i := 1; i <= 4; i++ {
		calls = append(calls, model.ToolCall{
			ID: fmt.Sprintf("c%d", i), Name: "process_list", Arguments: `{"fail":false,"x":1}`,
		})
	}
	a, mem, _ := budgetTestAgent(t, scriptedBatchProvider(batchResponse(calls...)), tool)
	out, err := a.Run(context.Background(), "do it four times")
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if out != "done" {
		t.Errorf("out = %q, want done", out)
	}
	if got := tool.calls.Load(); got != 4 {
		t.Errorf("tool executed %d times, want 4", got)
	}
	if got := len(toolResults(mem)); got != 4 {
		t.Errorf("tool results = %d, want 4", got)
	}
}

// P2-3: once the guard trips inside a batch, siblings after the
// refused repeat do not execute; a sibling before it keeps its
// normal execution. Linkage preserved for every call.
func TestFailLoopGuardSiblingsAfterTripRefused(t *testing.T) {
	tool := &flakyTool{}
	prov := &fakeProvider{chatFn: func(call int, _ model.ChatRequest) (*model.ChatResponse, error) {
		switch call {
		case 1, 2:
			return toolCallResponse(fmt.Sprintf("c%d", call), "process_list", `{"fail":true,"x":1}`), nil
		case 3:
			return batchResponse(
				model.ToolCall{ID: "before", Name: "process_list", Arguments: `{"fail":false,"x":2}`},
				model.ToolCall{ID: "repeat", Name: "process_list", Arguments: `{"fail":true,"x":1}`},
				model.ToolCall{ID: "after", Name: "process_list", Arguments: `{"fail":false,"x":3}`},
			), nil
		}
		return textResponse("should not reach"), nil
	}}
	a, mem, _ := budgetTestAgent(t, prov, tool)
	_, err := a.Run(context.Background(), "try")
	var loopErr *FailLoopError
	if !errors.As(err, &loopErr) {
		t.Fatalf("err = %v, want *FailLoopError", err)
	}
	// 2 failures + the "before" sibling; "repeat" and "after"
	// must not execute.
	if got := tool.calls.Load(); got != 3 {
		t.Errorf("tool executed %d times, want 3 (2 failures + before sibling)", got)
	}
	results := toolResults(mem)
	if len(results) != 5 {
		t.Fatalf("tool results = %d, want 5 (linkage preserved)", len(results))
	}
	byID := map[string]string{}
	for _, r := range results {
		byID[r.ToolCallID] = r.Content
	}
	if !strings.Contains(byID["before"], "ok result") {
		t.Errorf("before sibling result = %q, want its normal success", byID["before"])
	}
	if !strings.Contains(byID["repeat"], "was not executed") {
		t.Errorf("repeat result = %q, want refusal", byID["repeat"])
	}
	if !strings.Contains(byID["after"], "was not executed") {
		t.Errorf("after sibling result = %q, want refusal (guard already tripped)", byID["after"])
	}
}

// P2-4 retention: persisted results are swept by age (7 days)
// and count (newest 200 kept); files that are not ours are
// never deleted.
func TestPersistRetentionSweepAgeAndCount(t *testing.T) {
	write := func(t *testing.T, path string, age time.Duration) {
		t.Helper()
		if err := os.WriteFile(path, []byte("old result"), 0o600); err != nil {
			t.Fatal(err)
		}
		mt := time.Now().Add(-age)
		if err := os.Chtimes(path, mt, mt); err != nil {
			t.Fatal(err)
		}
	}

	t.Run("age", func(t *testing.T) {
		dir := t.TempDir()
		store := filepath.Join(dir, "tool-results")
		if err := os.MkdirAll(store, 0o700); err != nil {
			t.Fatal(err)
		}
		write(t, filepath.Join(store, "20260101-000000-1-1-calculator.txt"), 30*24*time.Hour)
		write(t, filepath.Join(store, "20261214-000000-1-2-calculator.txt"), time.Hour)
		write(t, filepath.Join(store, "keepme.txt"), 30*24*time.Hour)
		s := fix1State(store)
		s.admit("calculator", strings.Repeat("x", 5000))
		if _, err := os.Stat(filepath.Join(store, "20260101-000000-1-1-calculator.txt")); !os.IsNotExist(err) {
			t.Errorf("30-day-old persisted result survived the sweep (err=%v)", err)
		}
		if _, err := os.Stat(filepath.Join(store, "20261214-000000-1-2-calculator.txt")); err != nil {
			t.Errorf("recent persisted result was swept: %v", err)
		}
		if _, err := os.Stat(filepath.Join(store, "keepme.txt")); err != nil {
			t.Errorf("foreign file was swept: %v", err)
		}
	})

	t.Run("count", func(t *testing.T) {
		dir := t.TempDir()
		store := filepath.Join(dir, "tool-results")
		if err := os.MkdirAll(store, 0o700); err != nil {
			t.Fatal(err)
		}
		for i := 0; i < 205; i++ {
			write(t, filepath.Join(store, fmt.Sprintf("20261214-000000-1-%d-calculator.txt", i)),
				time.Duration(205-i)*time.Minute)
		}
		s := fix1State(store)
		s.admit("calculator", strings.Repeat("x", 5000))
		entries, err := os.ReadDir(store)
		if err != nil {
			t.Fatal(err)
		}
		if len(entries) > 200 {
			t.Errorf("store holds %d files after sweep, want <= 200", len(entries))
		}
		// Newest pre-existing file survives; oldest is gone.
		if _, err := os.Stat(filepath.Join(store, "20261214-000000-1-204-calculator.txt")); err != nil {
			t.Errorf("newest pre-existing result was swept: %v", err)
		}
		if _, err := os.Stat(filepath.Join(store, "20261214-000000-1-0-calculator.txt")); !os.IsNotExist(err) {
			t.Errorf("oldest result survived the count sweep (err=%v)", err)
		}
	})
}

// P2-4: a symlinked store dir is not followed — persistence
// fails open (preview + notice without a path), nothing is
// written through the link.
func TestPersistSymlinkedStoreDirNotFollowed(t *testing.T) {
	dir := t.TempDir()
	elsewhere := filepath.Join(dir, "elsewhere")
	if err := os.MkdirAll(elsewhere, 0o700); err != nil {
		t.Fatal(err)
	}
	store := filepath.Join(dir, "tool-results")
	if err := os.Symlink(elsewhere, store); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	s := fix1State(store)
	admitted, truncated := s.admit("calculator", strings.Repeat("x", 5000))
	if !truncated {
		t.Fatal("admit not truncated")
	}
	entries, err := os.ReadDir(elsewhere)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Errorf("persist wrote %d files through the symlinked store dir", len(entries))
	}
	if strings.Contains(admitted, "saved to") {
		t.Errorf("notice claims a saved path despite refused persistence: %.300q", admitted)
	}
	if len(admitted) > 1024+512 {
		t.Errorf("admitted = %d, want bounded", len(admitted))
	}

	// A symlink inside the store wearing our filename shape is
	// removed by the sweep, its target untouched.
	dir2 := t.TempDir()
	store2 := filepath.Join(dir2, "tool-results")
	if err := os.MkdirAll(store2, 0o700); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(dir2, "target.txt")
	if err := os.WriteFile(target, []byte("precious"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(store2, "20260101-000000-1-1-calculator.txt")
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	fix1State(store2).admit("calculator", strings.Repeat("x", 5000))
	if _, err := os.Lstat(link); !os.IsNotExist(err) {
		t.Errorf("planted symlink survived the sweep (err=%v)", err)
	}
	if b, err := os.ReadFile(target); err != nil || string(b) != "precious" {
		t.Errorf("symlink target altered: %q err=%v", b, err)
	}
}
