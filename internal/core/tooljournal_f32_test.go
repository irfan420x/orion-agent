package core

import "testing"

// F32 (stability FIX-PLAN): journal identity must not round
// numbers through float64. 9007199254740992 and
// 9007199254740993 are distinct calls; equivalent objects
// (key order, number spelling) are the same call; an
// uncertain (pending) replay must not auto-repeat a side
// effect. agent_tools (journalArg) and toolbudget (failKey /
// dedup / semantic keys) share the canonicaliser, so they
// must agree.

func TestF32CanonicalBigNumbersDistinct(t *testing.T) {
	pairs := [][2]string{
		{`{"n":9007199254740992}`, `{"n":9007199254740993}`},
		{`{"n":-9007199254740992}`, `{"n":-9007199254740993}`},
		{`{"a":{"n":9007199254740992}}`, `{"a":{"n":9007199254740993}}`},
		{`{"a":[1,9007199254740992]}`, `{"a":[1,9007199254740993]}`},
		// Beyond uint64 too: exact digits, not a wider float.
		{`{"n":18446744073709551616}`, `{"n":18446744073709551617}`},
		{`{"n":0.123456789012345678}`, `{"n":0.123456789012345679}`},
		{`{"n":1e100}`, `{"n":1.0000000000000001e100}`},
	}
	for _, p := range pairs {
		if a, b := CanonicalToolArguments(p[0]), CanonicalToolArguments(p[1]); a == b {
			t.Errorf("distinct numbers canonicalise identically: %s and %s -> %q", p[0], p[1], a)
		}
	}
}

func TestF32CanonicalEquivalentFormsSame(t *testing.T) {
	pairs := [][2]string{
		// Key order with a big number: same object, same key.
		{`{"b":9007199254740993,"a":2}`, `{"a":2,"b":9007199254740993}`},
		// Number spellings of one value stay one call (the
		// pre-F32 1.0 == 1 behaviour is intentional).
		{`{"n":1}`, `{"n":1.0}`},
		{`{"n":1}`, `{"n":1e0}`},
		{`{"n":1}`, `{"n":10e-1}`},
		{`{"n":1.5}`, `{"n":1.50}`},
		{`{"n":0}`, `{"n":-0}`},
		{`{"n":0}`, `{"n":0.000}`},
		{`{"n":1e21}`, `{"n":1000000000000000000000}`},
		{`{"n":1e100}`, `{"n":10e99}`},
		{`{"n":123.456}`, `{"n":123456e-3}`},
	}
	for _, p := range pairs {
		if a, b := CanonicalToolArguments(p[0]), CanonicalToolArguments(p[1]); a != b {
			t.Errorf("equivalent objects canonicalise differently: %s -> %q, %s -> %q", p[0], a, p[1], b)
		}
	}
	// A single complete JSON value only: trailing data must
	// never key as the first value alone.
	if got := CanonicalToolArguments(`{"a":9007199254740993} {"a":1}`); got == CanonicalToolArguments(`{"a":9007199254740993}`) {
		t.Errorf("trailing data canonicalised as first value: %q", got)
	}
}

func TestF32JournalReplayBigNumberDistinct(t *testing.T) {
	dir := t.TempDir()
	j, err := NewToolJournal(dir)
	if err != nil {
		t.Fatalf("NewToolJournal: %v", err)
	}
	id := TaskIdentity{Surface: "telegram", ChatID: 11, UpdateID: 701}
	args993 := CanonicalToolArguments(`{"action":"click","n":9007199254740993,"selector":"#x"}`)
	if err := j.RecordTask(id, "browser", args993, "done-993", 0, false); err != nil {
		t.Fatalf("RecordTask: %v", err)
	}
	// Key-order variant of the same call replays.
	reordered := CanonicalToolArguments(`{"selector":"#x","n":9007199254740993,"action":"click"}`)
	if got, failed, ok := j.LookupTask(id, "browser", reordered, 0); !ok || failed || got != "done-993" {
		t.Errorf("LookupTask reordered = %q failed=%v ok=%v, want done-993 hit", got, failed, ok)
	}
	// The neighbouring big number is a different call: no replay.
	args992 := CanonicalToolArguments(`{"action":"click","n":9007199254740992,"selector":"#x"}`)
	if got, _, ok := j.LookupTask(id, "browser", args992, 0); ok {
		t.Errorf("LookupTask 9007199254740992 hit %q, want miss (distinct from ...993)", got)
	}
}

func TestF32UncertainReplayNoAutoRepeat(t *testing.T) {
	dir := t.TempDir()
	j, err := NewToolJournal(dir)
	if err != nil {
		t.Fatalf("NewToolJournal: %v", err)
	}
	id := TaskIdentity{Surface: "telegram", ChatID: 11, UpdateID: 702}
	args993 := CanonicalToolArguments(`{"action":"click","n":9007199254740993,"selector":"#x"}`)
	if _, _, replayed, err := j.BeginBrowserEffect(id, "browser", args993, 0); err != nil || replayed {
		t.Fatalf("BeginBrowserEffect replayed=%v err=%v, want fresh intent", replayed, err)
	}
	before := len(j.Records(id.UpdateID))
	// Uncertain outcome (pending intent, no completion): a
	// re-delivered identical call must surface the unknown
	// effect, never dispatch again — and append no new intent.
	text, failed, replayed, err := j.BeginBrowserEffect(id, "browser", args993, 0)
	if err != nil || !replayed || !failed || text != unknownBrowserEffect {
		t.Errorf("BeginBrowserEffect uncertain replay = %q failed=%v replayed=%v err=%v, want unknown-effect replay", text, failed, replayed, err)
	}
	if got, failed, ok := j.LookupTask(id, "browser", args993, 0); !ok || !failed || got != unknownBrowserEffect {
		t.Errorf("LookupTask pending = %q failed=%v ok=%v, want unknown-effect", got, failed, ok)
	}
	// A distinct neighbouring number is not the pending call,
	// but one uncertain mutation still blocks further mutation
	// dispatch in this task instead of auto-repeating effects.
	args992 := CanonicalToolArguments(`{"action":"click","n":9007199254740992,"selector":"#x"}`)
	if _, _, ok := j.LookupTask(id, "browser", args992, 0); ok {
		t.Error("LookupTask 9007199254740992 hit pending ...993 record, want miss")
	}
	if _, _, replayed, err := j.BeginBrowserEffect(id, "browser", args992, 0); err != nil || !replayed {
		t.Errorf("BeginBrowserEffect distinct-after-uncertain replayed=%v err=%v, want blocked replay", replayed, err)
	}
	if after := len(j.Records(id.UpdateID)); after != before {
		t.Errorf("journal records grew %d -> %d on uncertain replay, want no new intent", before, after)
	}
}

func TestF32BudgetKeysBigNumbersDistinct(t *testing.T) {
	// toolbudget failKey (generic path) agrees with the journal.
	if failKey("some_tool", `{"n":9007199254740992}`) == failKey("some_tool", `{"n":9007199254740993}`) {
		t.Error("failKey conflates 9007199254740992 and 9007199254740993")
	}
	if failKey("some_tool", `{"b":9007199254740993,"a":1}`) != failKey("some_tool", `{"a":1,"b":9007199254740993}`) {
		t.Error("failKey key-order variants differ")
	}
	// Semantic-field path (shell_exec timeout stays in the
	// failure key): big timeout values stay distinct, and
	// equivalent spellings stay one call.
	if failKey("shell_exec", `{"command":"ls","timeout_seconds":9007199254740992}`) ==
		failKey("shell_exec", `{"command":"ls","timeout_seconds":9007199254740993}`) {
		t.Error("failKey shell_exec conflates big timeout_seconds values")
	}
	if failKey("shell_exec", `{"command":"ls","timeout_seconds":30}`) !=
		failKey("shell_exec", `{"command":"ls","timeout_seconds":30.0}`) {
		t.Error("failKey shell_exec 30 vs 30.0 differ")
	}
	// Dedup semantic path (file_read start_line is numeric).
	if dedupKey1246("file_read", `{"path":"/x","start_line":9007199254740992}`) ==
		dedupKey1246("file_read", `{"path":"/x","start_line":9007199254740993}`) {
		t.Error("dedupKey1246 conflates big start_line values")
	}
}
