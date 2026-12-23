package tools

// r875 tabhold875 RED: benchmark legs must act on the unique
// tab already on the approved origin, not blindly tab #1.

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func tabhold875Contexts(f *fakeSessionServer, method string) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for i, c := range f.calls {
		if c != method {
			continue
		}
		var p struct {
			Context string `json:"context"`
			Target  struct {
				Context string `json:"context"`
			} `json:"target"`
		}
		_ = json.Unmarshal([]byte(f.params[i]), &p)
		if p.Context != "" {
			out = append(out, p.Context)
		} else {
			out = append(out, p.Target.Context)
		}
	}
	return out
}

func TestTabHold875NavigateReusesUniqueApprovedOriginTab(t *testing.T) {
	f := newFakeBiDi(t)
	f.treeURLs875 = []string{"https://cdn.example/", "https://example.com/account"}
	tool := sessionTool(f.port(t))
	_, err := tool.Execute(context.Background(), json.RawMessage(
		`{"action":"navigate","url":"https://example.com/account/subscription"}`))
	if err != nil {
		t.Fatalf("navigate: %v", err)
	}
	got := tabhold875Contexts(f, "browsingContext.navigate")
	if len(got) != 1 || got[0] != "ctx-2" {
		t.Fatalf("navigate contexts = %v, want [ctx-2] (unique approved-origin tab, not first tab)", got)
	}
}

func TestTabHold875VerifyReadsUniqueApprovedOriginTab(t *testing.T) {
	f := newFakeBiDi(t)
	f.treeURLs875 = []string{"https://cdn.example/", "https://example.com/account"}
	f.locationURL = "https://example.com/account"
	f.evalReply = `{"title":"Account","url":"https://example.com/account","text":"Your plan Spotify Free","elements":[]}`
	tool := sessionTool(f.port(t))
	out, err := tool.ExecuteResult(context.Background(), json.RawMessage(
		`{"action":"verify","text":"Free","expect_origin":"https://example.com"}`))
	if err != nil {
		t.Fatalf("verify: %v", err)
	}
	if out.Failed || !strings.Contains(out.Text, "VERIFY PASS") {
		t.Fatalf("verify out = %+v, want successful VERIFY PASS", out)
	}
	// Same page and successful protocol response, but the predicate
	// does not hold. Preserve diagnostic evidence while marking the
	// operation failed for metrics and the agent loop.
	failed, err := tool.ExecuteResult(context.Background(), json.RawMessage(
		`{"action":"verify","text":"Paid membership","expect_origin":"https://example.com"}`))
	if err != nil || !failed.Failed || !strings.Contains(failed.Text, "VERIFY FAIL") {
		t.Fatalf("negative verify = %+v, %v; want typed failure and evidence", failed, err)
	}
	for _, ctxID := range tabhold875Contexts(f, "script.evaluate") {
		if ctxID != "ctx-2" {
			t.Fatalf("evaluate on %q, want only ctx-2 (unique approved-origin tab)", ctxID)
		}
	}
}

func TestTabHold875AmbiguousOrNoMatchKeepsFirstTab(t *testing.T) {
	for name, tree := range map[string][]string{
		"duplicate origin": {"https://example.com/a", "https://example.com/b"},
		"no match":         {"https://cdn.example/", "https://rebind.example/"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFakeBiDi(t)
			f.treeURLs875 = tree
			tool := sessionTool(f.port(t))
			_, err := tool.Execute(context.Background(), json.RawMessage(
				`{"action":"navigate","url":"https://example.com/account"}`))
			if err != nil {
				t.Fatalf("navigate: %v", err)
			}
			got := tabhold875Contexts(f, "browsingContext.navigate")
			if len(got) != 1 || got[0] != "ctx-1" {
				t.Fatalf("navigate contexts = %v, want [ctx-1] first-tab fallback", got)
			}
		})
	}
}
