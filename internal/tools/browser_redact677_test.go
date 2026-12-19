package tools

import (
	"strings"
	"testing"
)

// r677: redactBrowserURL must not echo query/fragment/userinfo
// secrets (email-code login links) into navigation/session/auto
// error text. u.Redacted() masks only the password.
func TestRedactBrowserURL677(t *testing.T) {
	leaks := []struct{ in, secret string }{
		{"https://accounts.example.com/cb?code=SECRET677&next=/home", "SECRET677"},
		{"https://accounts.example.com/cb#access_token=SECRET677", "SECRET677"},
		{"https://user:SECRET677@accounts.example.com/cb?code=SECRET677", "SECRET677"},
		{"HTTPS://accounts.example.com/cb?code=SECRET677", "SECRET677"},
		{"http://accounts.example.com/cb?code=SECRET677", "SECRET677"},
		{"file:///home/user/SECRET677.txt?x=SECRET677", "SECRET677"},
		{"javascript:alert('SECRET677')", "SECRET677"},
		{"blob:https://example.com/SECRET677", "SECRET677"},
		{"ws://example.com/socket?token=SECRET677", "SECRET677"},
		{"mailto:someone@example.com?subject=SECRET677", "SECRET677"},
	}
	for _, tc := range leaks {
		if out := redactBrowserURL(tc.in); strings.Contains(out, tc.secret) {
			t.Errorf("redactBrowserURL(%q) = %q, leaks secret", tc.in, out)
		}
	}
	// Innocent forms stay informative / byte-stable.
	stable := map[string]string{
		"https://example.com/account/plan": "https://example.com/account/plan",
		"https://example.com/":             "https://example.com/",
		"about:blank":                      "about:blank",
		"data:text/html,<b>hi</b>":         "data:text/html (inline)",
	}
	for in, want := range stable {
		if out := redactBrowserURL(in); out != want {
			t.Errorf("redactBrowserURL(%q) = %q, want %q", in, out, want)
		}
	}
	// Host/path survive so the error still names the page.
	if out := redactBrowserURL("https://accounts.example.com/cb?code=SECRET677"); out != "https://accounts.example.com/cb" {
		t.Errorf("host/path not preserved: %q", out)
	}
}
