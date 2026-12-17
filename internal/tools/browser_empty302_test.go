package tools

// r302 browser-empty: a headless extract that renders no visible
// text and no links (JS shell / consent / bot wall on HTTP 200)
// must not stop the auto ladder at "headless extract worked" —
// the Firefox session / real window legs exist for exactly this.

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func TestBrowserEmpty302ContentlessPredicate(t *testing.T) {
	cases := []struct {
		name string
		page *browserPage
		want bool
	}{
		{"nil page", nil, false},
		{"empty", &browserPage{Title: "Just a moment"}, true},
		{"whitespace only", &browserPage{Text: " \n\t "}, true},
		{"text", &browserPage{Text: "Hello"}, false},
		{"links only rendered", &browserPage{Links: []struct {
			Text string `json:"text"`
			Href string `json:"href"`
		}{{Text: "More", Href: "https://example.com/more"}}}, false},
	}
	for _, c := range cases {
		if got := headlessContentless302(c.page); got != c.want {
			t.Errorf("%s: headlessContentless302 = %v, want %v", c.name, got, c.want)
		}
	}
}

func TestBrowserAutoEmptyHeadlessFallsThrough302(t *testing.T) {
	swapResolver(t, publicResolver())
	f := newFakeCDP(t)
	f.extractJSON = `{"title":"Just a moment","url":"https://example.com/","text":"","links":[]}`
	tool, _, _, _ := browserToolForTest(t, f)
	launched := false
	tool.launchURL = func(ctx context.Context, rawURL string) (string, error) {
		launched = true
		return "launched via xdg-open: pid 42 (verification: unverified)", nil
	}
	res, err := tool.ExecuteResult(context.Background(),
		json.RawMessage(`{"action":"auto","url":"https://example.com/","wait_ms":0}`))
	if err != nil {
		t.Fatalf("auto: %v", err)
	}
	if strings.Contains(res.Text, "headless extract worked") {
		t.Fatalf("contentless headless claimed worked:\n%s", res.Text)
	}
	if !launched {
		t.Fatalf("launch leg never tried after contentless headless:\n%s", res.Text)
	}
	for _, want := range []string{"no visible text or links", "handed the URL to the real-browser launch chain"} {
		if !strings.Contains(res.Text, want) {
			t.Errorf("auto result missing %q:\n%s", want, res.Text)
		}
	}
}

func TestBrowserAutoContentfulHeadlessStillTerminal302(t *testing.T) {
	swapResolver(t, publicResolver())
	f := newFakeCDP(t) // default extractJSON has text + a link
	tool, _, _, _ := browserToolForTest(t, f)
	tool.launchURL = func(ctx context.Context, rawURL string) (string, error) {
		t.Fatal("launch leg must not run after contentful headless")
		return "", nil
	}
	res, err := tool.ExecuteResult(context.Background(),
		json.RawMessage(`{"action":"auto","url":"https://example.com/","wait_ms":0}`))
	if err != nil {
		t.Fatalf("auto: %v", err)
	}
	if !strings.Contains(res.Text, "headless extract worked") ||
		!strings.Contains(res.Text, "Hello from the page.") {
		t.Fatalf("contentful headless must stay terminal success:\n%s", res.Text)
	}
}
