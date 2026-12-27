package core

// Round 305 Lane B browser-first (Atlas groq fail 16739f58):
// 1. In-band screenshot failure (err==nil, Failed=true: aux vision
//    describe failed / no vision route) logged NOTHING, so errors.log
//    had no screenshot entry and the reason was lost.
// 2. Launch fail + browser fail in one turn armed no guard (identical-
//    fail needs x2 per tool, same-error needs identical text, r290
//    covers observation successes only), so screenshot retries burned
//    steps to 89,943 tokens. Fail-fast: observation refused with a
//    steering stub carrying both reasons verbatim; stubborn repeat
//    trips the typed loop error.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log"
	"strings"
	"testing"

	"github.com/irfan/orion/internal/model"
	"github.com/irfan/orion/internal/permissions"
	"github.com/irfan/orion/internal/tools"
)

// inBandShotTool mimics screenshot's aux-failure shape: summary JSON
// with description_error as the last field, typed Failed, err==nil.
type inBandShotTool struct{ calls int }

func (s *inBandShotTool) Name() string        { return "screenshot" }
func (s *inBandShotTool) Description() string { return "shot stub" }
func (s *inBandShotTool) RiskClass() permissions.Class {
	return permissions.ClassNetwork
}
func (s *inBandShotTool) Definition() model.ToolDefinition {
	return model.ToolDefinition{Name: "screenshot", Description: "shot stub", Parameters: map[string]any{"type": "object"}}
}
func (s *inBandShotTool) Execute(ctx context.Context, args json.RawMessage) (string, error) {
	res, err := s.ExecuteResult(ctx, args)
	return res.Text, err
}
func (s *inBandShotTool) ExecuteResult(_ context.Context, _ json.RawMessage) (tools.ToolResult, error) {
	s.calls++
	return tools.ToolResult{
		Text:   `{"backend":"portal","session":"wayland","file":"/tmp/x.png","width":1920,"height":1080,"vision_route":"aux","description_error":"402 insufficient balance for aux vision"}`,
		Failed: true,
	}, nil
}

func TestInBandScreenshotFailureLoggedVerbatim(t *testing.T) {
	shot := &inBandShotTool{}
	a, _ := obsAgent(t, stepProvider(obsCall("1", "screenshot")), shot)
	var logBuf bytes.Buffer
	a.SetLogger(log.New(&logBuf, "orion: ", log.LstdFlags))
	if _, err := a.Run(context.Background(), "what is on screen"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	got := logBuf.String()
	if !strings.Contains(got, `tool "screenshot" failed`) {
		t.Fatalf("log = %q, want in-band screenshot failure line (errors.log classify needs a fail word)", got)
	}
	if !strings.Contains(got, "402 insufficient balance for aux vision") {
		t.Fatalf("log = %q, want description_error reason verbatim", got)
	}
}

func failFastAgent(t *testing.T, p model.Provider) (*Agent, *fakeStore, *obsStubTool, *obsStubTool) {
	t.Helper()
	launch := &typedStubTool{name: "launch", err: errors.New("6 methods: pid exited, no matching process after 5000ms")}
	browser := &typedStubTool{name: "browser", err: errors.New("navigate failed: no browser session on 9222")}
	shot := &obsStubTool{name: "screenshot"}
	ground := &obsStubTool{name: "ground"}
	a, mem := obsAgent(t, p, launch, browser, shot, ground)
	return a, mem, shot, ground
}

func TestDesktopFailFastRefusesScreenshotAfterLaunchBrowserFail(t *testing.T) {
	a, mem, shot, _ := failFastAgent(t, stepProvider(
		obsCall("1", "launch"), model.ToolCall{ID: "2", Name: "browser", Arguments: `{"action":"navigate","url":"https://example.com"}`},
		obsCall("3", "screenshot"), // refused: stub, no execution
	))
	out, err := a.Run(context.Background(), "open groq login")
	if err != nil || out != "done" {
		t.Fatalf("Run = %q, %v; want done, nil (first refusal is a steering stub)", out, err)
	}
	if got := shot.calls.Load(); got != 0 {
		t.Fatalf("screenshot executed %d times, want 0 after launch+browser both failed", got)
	}
	_, texts := toolMessageBytes(mem)
	if len(texts) != 3 {
		t.Fatalf("tool results = %d, want 3", len(texts))
	}
	stub := texts[2]
	for _, want := range []string{"fail-fast", "unknown", "pid exited", "no browser session"} {
		if !strings.Contains(stub, want) {
			t.Fatalf("stub = %q, want %q (both failure reasons verbatim + honest unknown)", stub, want)
		}
	}
}

func TestDesktopFailFastStubbornObservationTrips(t *testing.T) {
	a, _, shot, ground := failFastAgent(t, stepProvider(
		obsCall("1", "launch"), model.ToolCall{ID: "2", Name: "browser", Arguments: `{"action":"navigate","url":"https://example.com"}`},
		obsCall("3", "screenshot"), // stub
		obsCall("4", "ground"),     // trips
		obsCall("5", "screenshot"), // never reached
	))
	_, err := a.Run(context.Background(), "open groq login")
	var loopErr *FailLoopError
	if !errors.As(err, &loopErr) || !loopErr.DesktopFailFast {
		t.Fatalf("Run err = %v, want FailLoopError{DesktopFailFast:true}", err)
	}
	if shot.calls.Load() != 0 || ground.calls.Load() != 0 {
		t.Fatalf("executions shot=%d ground=%d, want 0/0", shot.calls.Load(), ground.calls.Load())
	}
}

// One leg only, or a success clearing a leg, must not arm the guard:
// screenshot after a lone launch failure is legitimate diagnosis.
func TestDesktopFailFastNotArmedBySingleLeg(t *testing.T) {
	a, _, shot, _ := failFastAgent(t, stepProvider(
		obsCall("1", "launch"), obsCall("2", "screenshot"),
	))
	if _, err := a.Run(context.Background(), "open groq login"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := shot.calls.Load(); got != 1 {
		t.Fatalf("screenshot executed %d times, want 1 (only launch failed)", got)
	}
}

func TestDesktopFailFastSuccessClearsLeg(t *testing.T) {
	launch := &typedStubTool{name: "launch", err: errors.New("pid exited")}
	browser := &typedStubTool{name: "browser", result: `{"title":"GroqCloud"}`}
	shot := &obsStubTool{name: "screenshot"}
	// browser fails first via a second agent would need stateful stub;
	// here launch fails, browser succeeds: never both legs down.
	a, _ := obsAgent(t, stepProvider(
		obsCall("1", "launch"), model.ToolCall{ID: "2", Name: "browser", Arguments: `{"action":"navigate","url":"https://example.com"}`}, obsCall("3", "screenshot"),
	), launch, browser, shot)
	if _, err := a.Run(context.Background(), "open groq login"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := shot.calls.Load(); got != 1 {
		t.Fatalf("screenshot executed %d times, want 1 (browser succeeded)", got)
	}
}
