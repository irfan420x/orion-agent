package tools

// r1203 routing1203 (song1202 FAIL: 52989tok ceiling, shell_exec
// core-available yet model looped DDG curl/web_fetch/calculator/
// tool_search, never yt-dlp; tool_search revealed subagent_*+
// cron_once). Root cause: no model-facing surface named the
// download route (shell_exec description + system prompt silent
// on yt-dlp; no hidden download tool exists), and SearchDeferred
// any-word scoring filled the 5 reveal slots with single-word
// description hits. Deterministic bundle fix, no language intent.

import (
	"strings"
	"testing"
)

// A multi-word purpose query with no real deferred match must
// reveal nothing, not single-word description hits: the model
// is then told to use a listed (core) tool instead of carrying
// five irrelevant definitions on every later step.
func TestSearchDeferredMultiWordPrecision1203(t *testing.T) {
	reg := fullTestRegistry(t)
	for _, q := range []string{"download song", "download music video", "play song"} {
		if found := reg.SearchDeferred(q, 5); len(found) != 0 {
			t.Errorf("SearchDeferred(%q) = %v, want none (no hidden download/media tool; core shell_exec owns it)", q, toolNames(found))
		}
	}
	// Real purpose discovery still works: name hit or >=2 words.
	if found := reg.SearchDeferred("schedule a reminder", 5); !contains(toolNames(found), "cron_schedule") {
		t.Errorf("SearchDeferred(schedule a reminder) = %v, want cron_schedule among them", toolNames(found))
	}
	if found := reg.SearchDeferred("screenshot elements", 5); !contains(toolNames(found), "ground") {
		t.Errorf("SearchDeferred(screenshot elements) = %v, want ground among them", toolNames(found))
	}
	if found := reg.SearchDeferred("open folder", 5); !contains(toolNames(found), "launch") {
		t.Errorf("SearchDeferred(open folder) = %v, want launch among them", toolNames(found))
	}
	// Single-word discovery unchanged.
	if found := reg.SearchDeferred("screenshot", 5); len(found) != 1 || found[0].Name() != "screenshot" {
		t.Errorf("SearchDeferred(screenshot) = %v, want exactly [screenshot]", toolNames(found))
	}
}

// shell_exec is core (offered step 1); its description must name
// the download route so a download order routes there directly
// instead of web search / tool_search detours.
func TestShellExecDescriptionNamesDownloadRoute1203(t *testing.T) {
	reg := fullTestRegistry(t)
	tool, ok := reg.Get("shell_exec")
	if !ok {
		t.Fatal("shell_exec not registered")
	}
	desc := tool.Description()
	for _, want := range []string{"yt-dlp", "download"} {
		if !strings.Contains(strings.ToLower(desc), want) {
			t.Errorf("shell_exec description %q missing %q", desc, want)
		}
	}
	if !IsCoreTool("shell_exec") {
		t.Error("shell_exec must stay core (offered on step 1)")
	}
}
