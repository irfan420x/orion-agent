package tools

// r299: a BiDi navigate that times out (or otherwise fails) AFTER
// the request was sent may already have landed in the tab. It must
// classify terminal-unknown / verified=no, never a plain failure
// the model blind-retries or the auto ladder relaunches same-URL.
// Innocent failures (never sent / provably refused) keep existing
// semantics.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

func navTimeout299Tool(t *testing.T) (*browserTool, *bool) {
	t.Helper()
	f := newFakeBiDi(t)
	f.hangOn = "browsingContext.navigate" // sent, never answered
	old := browserSessionTimeout
	browserSessionTimeout = 400 * time.Millisecond
	t.Cleanup(func() { browserSessionTimeout = old })
	tool, err := newBrowserTool(BrowserDeps{
		Enabled: false, SessionEnabled: true, BiDiPort: f.port(t),
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	launched := false
	tool.launchURL = func(ctx context.Context, rawURL string) (string, error) {
		launched = true
		return "launched via xdg-open", nil
	}
	return tool, &launched
}

func TestBrowserNavTimeout299DirectNavigateMayHaveLanded(t *testing.T) {
	tool, launched := navTimeout299Tool(t)
	_, err := tool.ExecuteResult(context.Background(),
		json.RawMessage(`{"action":"navigate","url":"https://example.com/page?token=SECRET299"}`))
	if err == nil {
		t.Fatal("hanging navigate must return an error")
	}
	if !errors.Is(err, errBrowserNavigateMayHaveLanded) {
		t.Fatalf("err = %v, want may-have-landed sentinel", err)
	}
	for _, want := range []string{"may have landed", "terminal state: unknown",
		"verified=no", "do not relaunch or re-navigate", "snapshot again",
		"https://example.com/page"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("err %q missing %q", err, want)
		}
	}
	if strings.Contains(err.Error(), "SECRET299") {
		t.Errorf("err leaked URL secret: %v", err)
	}
	if *launched {
		t.Fatal("direct navigate must never launch")
	}
}

func TestBrowserNavTimeout299AutoNoRelaunch(t *testing.T) {
	tool, launched := navTimeout299Tool(t)
	_, err := tool.ExecuteResult(context.Background(),
		json.RawMessage(`{"action":"auto","url":"https://example.com/page"}`))
	if err == nil || !errors.Is(err, errBrowserNavigateMayHaveLanded) {
		t.Fatalf("err = %v, want may-have-landed terminal error", err)
	}
	if *launched {
		t.Fatal("launchURL called after navigate may have landed (duplicate open)")
	}
}

func TestBrowserNavTimeout299ClassifierInnocentPreserved(t *testing.T) {
	mayHave := []error{
		context.DeadlineExceeded,
		context.Canceled,
		fmt.Errorf("DevTools connection lost: EOF"),
		fmt.Errorf("BiDi error unknown error: navigation failed"),
		fmt.Errorf("BiDi error timeout: wait timed out"),
	}
	for _, err := range mayHave {
		if !browserNavigateMayHaveLanded(err) {
			t.Errorf("%v: want may-have-landed", err)
		}
	}
	innocent := []error{
		fmt.Errorf("send browsingContext.navigate: write tcp: broken pipe"),
		fmt.Errorf("BiDi error invalid argument: bad url"),
		fmt.Errorf("BiDi error no such frame: context gone"),
		fmt.Errorf("BiDi error no such window: gone"),
		fmt.Errorf("BiDi error invalid session id: gone"),
		fmt.Errorf("BiDi error unsupported operation: nope"),
		errors.New("json: unsupported value"),
	}
	for _, err := range innocent {
		if browserNavigateMayHaveLanded(err) {
			t.Errorf("%v: want innocent (existing semantics)", err)
		}
	}
}
