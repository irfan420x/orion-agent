package tools

import (
	"testing"
	"time"
)

// r324 lane A: r287 active-tab guard respelling bypass.
// normalizeTabKey287 folded case/default-port/trailing-slash but
// not RFC-equivalent spellings of the same page, so web_fetch of
// a respelled active-tab URL slipped past the guard and fetched
// the tab page over plain HTTP (no login/JS/tab state).
func TestNormalizeTabKey324Respellings(t *testing.T) {
	same := [][2]string{
		// Host trailing dot.
		{"https://example.com/page", "https://example.com./page"},
		// (Percent-encoded host is an invalid URL for url.Parse,
		// refused upstream in web_fetch before the guard.)
		// Unreserved percent-encoding in path, both directions.
		{"https://example.com/~user", "https://example.com/%7Euser"},
		{"https://example.com/%7euser", "https://example.com/~user"},
		{"https://example.com/About", "https://example.com/%41bout"},
		// Escape hex case for reserved chars.
		{"https://example.com/a%2Fb", "https://example.com/a%2fb"},
		// Dot segments (browser parser resolves; fetch need not).
		{"https://example.com/page", "https://example.com/a/../page"},
		{"https://example.com/page", "https://example.com/./page"},
		{"https://example.com/a/page", "https://example.com/a/b/../page"},
		{"https://example.com/", "https://example.com/a/.."},
		{"https://example.com/", "https://example.com/.."},
		// Encoded dot segments are dot segments too (%2e).
		{"https://example.com/page", "https://example.com/%2e/page"},
		{"https://example.com/page", "https://example.com/a/%2E%2e/page"},
	}
	for _, pair := range same {
		a, b := normalizeTabKey287(pair[0]), normalizeTabKey287(pair[1])
		if a == "" || a != b {
			t.Errorf("normalizeTabKey287(%q)=%q vs (%q)=%q; want equal non-empty", pair[0], a, pair[1], b)
		}
	}

	distinct := [][2]string{
		// %2F is not a path separator.
		{"https://example.com/a/b", "https://example.com/a%2Fb"},
		// Path is case-sensitive.
		{"https://example.com/Page", "https://example.com/page"},
		// Different host / path / scheme stay distinct.
		{"https://example.com/page", "https://other.example/page"},
		{"https://example.com/page", "https://example.com/other"},
		{"https://example.com/page", "http://example.com/page"},
		// Double slash is not collapsed (WHATWG keeps it).
		{"https://example.com/page", "https://example.com//page"},
		// A segment merely containing dots is not a dot segment.
		{"https://example.com/page", "https://example.com/.../page"},
	}
	for _, pair := range distinct {
		a, b := normalizeTabKey287(pair[0]), normalizeTabKey287(pair[1])
		if a == b {
			t.Errorf("normalizeTabKey287(%q)=%q vs (%q)=%q; want distinct", pair[0], a, pair[1], b)
		}
	}
}

func TestActiveTabMatch324RespelledFetch(t *testing.T) {
	clearActiveTab287()
	t.Cleanup(clearActiveTab287)
	now := time.Now()
	recordActiveTabAt287("https://example.com/~user/page", "snapshot", now)
	for _, raw := range []string{
		"https://example.com./~user/page",
		"https://example.com/%7Euser/page",
		"https://example.com/x/../~user/page",
	} {
		if !activeTabMatch287(raw, now) {
			t.Errorf("activeTabMatch287(%q) = false; want respelled active tab refused", raw)
		}
	}
	if activeTabMatch287("https://example.com/~user/other", now) {
		t.Error("different page matched; innocent fetch must stay fail-open")
	}
}
