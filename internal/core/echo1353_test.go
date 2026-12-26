package core

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// echo1353 (Vega scope 2a5bc575): a canary under an innocuous
// argument key (q/query/text/url, nested) echoed in the result
// must not persist verbatim in the journal or replay. Every
// string arg value len>=8 is scrubbed, any key. Short values
// (<8) keep replay fidelity; so do the browser click label
// and a validated expect_origin (neighbour fix-forward, Vega
// FIX-NEEDED 1df3d7ec) — narrowly, see scrubbed cases below.
func TestToolJournalEcho1353InnocuousKeyCanaryNotPersisted(t *testing.T) {
	const canary = "CANARY-ECHO-1353-xyz"
	cases := []struct{ name, tool, args, echo string }{
		{"q", "web_search", `{"q":"` + canary + `"}`, canary},
		{"query", "web_search", `{"query":"` + canary + `"}`, canary},
		{"text", "echo", `{"text":"` + canary + `"}`, canary},
		{"url", "fetch", `{"url":"https://example.com/` + canary + `"}`, "https://example.com/" + canary},
		{"nested", "web_search", `{"filters":{"terms":["` + canary + `"]}}`, canary},
	}
	for i, tc := range cases {
		dir := t.TempDir()
		j, err := NewToolJournal(dir)
		if err != nil {
			t.Fatalf("%s: NewToolJournal: %v", tc.name, err)
		}
		id := TaskIdentity{Surface: "telegram", ChatID: 11, UpdateID: int64(800 + i)}
		args := CanonicalToolArguments(tc.args)
		result := "echo " + tc.echo + " done=yes"
		if err := j.RecordTask(id, tc.tool, args, result, 0, false); err != nil {
			t.Fatalf("%s: RecordTask: %v", tc.name, err)
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatalf("%s: ReadDir: %v", tc.name, err)
		}
		for _, e := range entries {
			raw, err := os.ReadFile(filepath.Join(dir, e.Name()))
			if err != nil {
				t.Fatalf("%s: read %s: %v", tc.name, e.Name(), err)
			}
			if strings.Contains(string(raw), canary) {
				t.Errorf("%s: journal %s persists canary verbatim:\n%s", tc.name, e.Name(), raw)
			}
			if !strings.Contains(string(raw), "[redacted]") {
				t.Errorf("%s: journal %s missing [redacted]:\n%s", tc.name, e.Name(), raw)
			}
		}
		got, failed, ok := j.LookupTask(id, tc.tool, args, 0)
		if !ok || failed || strings.Contains(got, canary) || !strings.Contains(got, "[redacted]") || !strings.Contains(got, "done=yes") {
			t.Errorf("%s: LookupTask = %q failed=%v ok=%v, want redacted replay with verdict", tc.name, got, failed, ok)
		}
	}
	// Fidelity: a short (<8) echoed value stays in replay.
	dir := t.TempDir()
	j, err := NewToolJournal(dir)
	if err != nil {
		t.Fatalf("NewToolJournal: %v", err)
	}
	id := TaskIdentity{Surface: "telegram", ChatID: 11, UpdateID: 900}
	args := CanonicalToolArguments(`{"action":"click","label":"OK"}`)
	if err := j.RecordTask(id, "browser", args, "clicked OK done=yes", 0, false); err != nil {
		t.Fatalf("RecordTask: %v", err)
	}
	got, _, ok := j.LookupTask(id, "browser", args, 0)
	if !ok || got != "clicked OK done=yes" {
		t.Errorf("short-label LookupTask = %q ok=%v, want fidelity preserved", got, ok)
	}
	// Neighbour fidelity (Vega FIX-NEEDED 1df3d7ec): a browser
	// click label len>=8 and a validated expect_origin stay in
	// replay, incl. inside a chain step, so a completed
	// mutation replays its real outcome.
	fidelity := []struct{ name, args, result string }{
		{"click", `{"action":"click","text":"Continue","expect_origin":"https://example.com"}`,
			"browser:Continue origin=https://example.com done=yes"},
		{"chain-click", `{"action":"chain","expect_origin":"https://example.com","steps":[{"action":"click","text":"Continue","expect_origin":"https://example.com"}]}`,
			"browser:Continue origin=https://example.com done=yes"},
	}
	for i, tc := range fidelity {
		j, err := NewToolJournal(t.TempDir())
		if err != nil {
			t.Fatalf("%s: NewToolJournal: %v", tc.name, err)
		}
		id := TaskIdentity{Surface: "telegram", ChatID: 11, UpdateID: int64(910 + i)}
		args := CanonicalToolArguments(tc.args)
		if err := j.RecordTask(id, "browser", args, tc.result, 0, false); err != nil {
			t.Fatalf("%s: RecordTask: %v", tc.name, err)
		}
		got, _, ok := j.LookupTask(id, "browser", args, 0)
		if !ok || got != tc.result {
			t.Errorf("%s: LookupTask = %q ok=%v, want label/origin fidelity %q", tc.name, got, ok, tc.result)
		}
	}
	// The exemption is narrow: an expect_origin carrying a
	// canary path, a typed value, and a click label that also
	// appears under a plain key are all still scrubbed.
	scrubbed := []struct{ name, args, echo string }{
		{"origin-canary", `{"action":"click","text":"Continue","expect_origin":"https://example.com/` + canary + `"}`,
			"https://example.com/" + canary},
		{"typed-value", `{"action":"type","value":"` + canary + `","expect_origin":"https://example.com"}`, canary},
		{"label-also-plain", `{"action":"click","text":"` + canary + `","q":"` + canary + `","expect_origin":"https://example.com"}`, canary},
		{"chain-typed", `{"action":"chain","expect_origin":"https://example.com","steps":[{"action":"type","value":"` + canary + `","expect_origin":"https://example.com"}]}`, canary},
	}
	for i, tc := range scrubbed {
		dir := t.TempDir()
		j, err := NewToolJournal(dir)
		if err != nil {
			t.Fatalf("%s: NewToolJournal: %v", tc.name, err)
		}
		id := TaskIdentity{Surface: "telegram", ChatID: 11, UpdateID: int64(920 + i)}
		args := CanonicalToolArguments(tc.args)
		if err := j.RecordTask(id, "browser", args, "echo "+tc.echo+" done=yes", 0, false); err != nil {
			t.Fatalf("%s: RecordTask: %v", tc.name, err)
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatalf("%s: ReadDir: %v", tc.name, err)
		}
		for _, e := range entries {
			raw, err := os.ReadFile(filepath.Join(dir, e.Name()))
			if err != nil {
				t.Fatalf("%s: read %s: %v", tc.name, e.Name(), err)
			}
			if strings.Contains(string(raw), canary) {
				t.Errorf("%s: journal %s persists canary verbatim:\n%s", tc.name, e.Name(), raw)
			}
		}
		got, _, ok := j.LookupTask(id, "browser", args, 0)
		if !ok || strings.Contains(got, canary) || !strings.Contains(got, "[redacted]") {
			t.Errorf("%s: LookupTask = %q ok=%v, want redacted replay", tc.name, got, ok)
		}
	}
}
