package core

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/irfan/orion/internal/browserargs"
)

// r583 mediachain583: Atlas a06ddbaa YouTube FAIL x2 — mediaplay580
// steer left the play leg to the model; snapshot 15k + click
// exactly-one denial vs a#video-title burned 115923/120099 tokens.
// The first browser navigate/snapshot/click on a media-play turn
// is rewritten deterministically into the media chain call.
func TestMediaChain583QueryExtraction(t *testing.T) {
	cases := map[string]string{
		"ekta bangla gan chalao":            "bangla song",
		"একটা বাংলা গান চালাও":              "বাংলা গান",
		"youtube e arijit singh gan chalao": "arijit singh",
		"play a Bengali song on youtube":    "bengali",
		"gan bajao":                         "song",
	}
	for in, want := range cases {
		if got := mediaQuery583(in); got != want {
			t.Errorf("mediaQuery583(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestMediaChain583RewriteFirstBrowserCall(t *testing.T) {
	var s toolTurnState
	s.armMediaChain583("ekta bangla gan chalao")
	for _, call := range []string{
		`{"action":"navigate","url":"https://www.youtube.com/"}`,
		`{"action":"snapshot"}`,
		`{"action":"click","selector":"a#video-title","expect_origin":"https://www.youtube.com"}`,
	} {
		var st toolTurnState
		st.armMediaChain583("ekta bangla gan chalao")
		out := st.rewriteMediaChain583("browser", call)
		if out == "" {
			t.Fatalf("no rewrite for %s", call)
		}
		a, err := browserargs.Parse([]byte(out))
		if err != nil {
			t.Fatalf("rewritten args do not parse: %v (%s)", err, out)
		}
		if !a.MediaChain583() {
			t.Errorf("rewritten call is not a media chain: %s", out)
		}
		if !strings.Contains(a.URL, "search_query=bangla+song") {
			t.Errorf("results URL missing owner query: %s", a.URL)
		}
	}
	_ = s
}

func TestMediaChain583LeavesWatchAndNonMediaAlone(t *testing.T) {
	var st toolTurnState
	st.armMediaChain583("ekta bangla gan chalao")
	if out := st.rewriteMediaChain583("browser",
		`{"action":"navigate","url":"https://www.youtube.com/watch?v=abc123"}`); out != "" {
		t.Errorf("watch navigate rewritten: %s", out)
	}
	// After a watch navigate the chain is done: snapshot passes.
	if out := st.rewriteMediaChain583("browser", `{"action":"snapshot"}`); out != "" {
		t.Errorf("snapshot after watch rewritten: %s", out)
	}
	var plain toolTurnState
	plain.armMediaChain583("what is 17*23+5?")
	if out := plain.rewriteMediaChain583("browser", `{"action":"snapshot"}`); out != "" {
		t.Errorf("non-media turn rewritten: %s", out)
	}
	// Model's own results query wins over the extracted query.
	var st2 toolTurnState
	st2.armMediaChain583("gan chalao")
	out := st2.rewriteMediaChain583("browser",
		`{"action":"navigate","url":"https://www.youtube.com/results?search_query=arijit+singh"}`)
	var decoded map[string]any
	if err := json.Unmarshal([]byte(out), &decoded); err != nil {
		t.Fatalf("rewrite not JSON: %v", err)
	}
	if url, _ := decoded["url"].(string); !strings.Contains(url, "arijit") {
		t.Errorf("model query not kept: %s", out)
	}
}
