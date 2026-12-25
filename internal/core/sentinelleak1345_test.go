package core

// sentinelleak1345 (Flag2): the greet1341 escape sentinel
// ORION_NEEDS_TOOLS is framework protocol and must never
// reach the user — not in streamed chunks (the Telegram
// edited message renders them live), not split across
// chunks, not as a final-answer variant, and not inside a
// partial summary. Root cause: chunks were forwarded to
// streamFn as they arrived, while the sentinel intercept
// ran only on the completed response with an exact-trim
// match.

import (
	"context"
	"strings"
	"testing"

	"github.com/irfan/orion/internal/model"
)

// chunkProvider1345 streams scripted chunk slices per call,
// so a sentinel can arrive split across chunk boundaries
// exactly as a real provider delivers it.
type chunkProvider1345 struct {
	calls  int
	script func(call int, req model.ChatRequest) (chunks []string, resp *model.ChatResponse)
}

func (p *chunkProvider1345) Name() string { return "chunk1345" }

func (p *chunkProvider1345) Chat(_ context.Context, req model.ChatRequest) (*model.ChatResponse, error) {
	p.calls++
	_, resp := p.script(p.calls, req)
	return resp, nil
}

func (p *chunkProvider1345) Stream(_ context.Context, req model.ChatRequest, fn func(chunk string) error) (*model.ChatResponse, error) {
	p.calls++
	chunks, resp := p.script(p.calls, req)
	for _, c := range chunks {
		if err := fn(c); err != nil {
			return nil, err
		}
	}
	return resp, nil
}

func assertNoSentinel1345(t *testing.T, where, s string) {
	t.Helper()
	if strings.Contains(strings.ToUpper(s), "ORION_NEEDS_TOOLS") {
		t.Fatalf("%s leaked the sentinel: %q", where, s)
	}
	// No recognisable partial prefix either: the edited
	// message must never show the protocol token forming.
	for _, prefix := range []string{"ORION_NEED", "ORION_NEE", "ORION_NE", "ORION_N", "ORION_"} {
		if strings.Contains(strings.ToUpper(s), prefix) {
			t.Fatalf("%s leaked sentinel prefix %q in %q", where, prefix, s)
		}
	}
}

// The live leak: direct turn, provider streams the sentinel
// in pieces, escapes, then answers. No chunk the caller
// receives — at any point, so no edited-message state —
// may contain the sentinel or its forming prefix.
func TestSentinelLeak1345StreamedDirectEscape(t *testing.T) {
	agent, _, _, _, _ := skillTestAgent(t)
	prov := &chunkProvider1345{script: func(call int, req model.ChatRequest) ([]string, *model.ChatResponse) {
		if call == 1 {
			return []string{"ORION_", "NEEDS_", "TOOLS"}, textResponse("ORION_NEEDS_TOOLS")
		}
		return []string{"Done", " — played it."}, textResponse("Done — played it.")
	}}
	agent.SetProvider(prov)
	var streamed strings.Builder
	out, err := agent.RunStream(context.Background(), "play", func(chunk string) error {
		streamed.WriteString(chunk)
		assertNoSentinel1345(t, "streamed-so-far", streamed.String())
		return nil
	})
	if err != nil {
		t.Fatalf("RunStream: %v", err)
	}
	if out != "Done — played it." {
		t.Fatalf("out = %q, want escaped answer", out)
	}
	assertNoSentinel1345(t, "streamed total", streamed.String())
	if !strings.Contains(streamed.String(), "Done") {
		t.Fatalf("streamed = %q, want the real answer streamed", streamed.String())
	}
}

// Innocent streaming is byte-identical once joined: text
// that merely starts like the sentinel, or ends a chunk on
// a prefix boundary, must still arrive whole.
func TestSentinelLeak1345InnocentStreamIntact(t *testing.T) {
	agent, _, _, _, _ := skillTestAgent(t)
	want := "ORION is a constellation; hello"
	prov := &chunkProvider1345{script: func(call int, req model.ChatRequest) ([]string, *model.ChatResponse) {
		return []string{"ORI", "ON is a constellation; hell", "o"}, textResponse(want)
	}}
	agent.SetProvider(prov)
	var streamed strings.Builder
	out, err := agent.RunStream(context.Background(), "tell me about orion please", func(chunk string) error {
		streamed.WriteString(chunk)
		return nil
	})
	if err != nil {
		t.Fatalf("RunStream: %v", err)
	}
	if out != want || streamed.String() != want {
		t.Fatalf("out=%q streamed=%q, want both %q", out, streamed.String(), want)
	}
}

// Embedded sentinel mid-answer, split across chunks, on a
// normal (non-direct) turn: scrubbed from stream and final.
func TestSentinelLeak1345EmbeddedScrubbed(t *testing.T) {
	agent, _, _, _, _ := skillTestAgent(t)
	prov := &chunkProvider1345{script: func(call int, req model.ChatRequest) ([]string, *model.ChatResponse) {
		return []string{"Working on it. ORION_NE", "EDS_TOOLS Almost there."},
			textResponse("Working on it. ORION_NEEDS_TOOLS Almost there.")
	}}
	agent.SetProvider(prov)
	var streamed strings.Builder
	out, err := agent.RunStream(context.Background(), "do the thing please now", func(chunk string) error {
		streamed.WriteString(chunk)
		assertNoSentinel1345(t, "streamed-so-far", streamed.String())
		return nil
	})
	if err != nil {
		t.Fatalf("RunStream: %v", err)
	}
	assertNoSentinel1345(t, "final", out)
	assertNoSentinel1345(t, "streamed total", streamed.String())
	if !strings.Contains(out, "Working on it.") || !strings.Contains(out, "Almost there.") {
		t.Fatalf("out = %q, want surrounding answer kept", out)
	}
}

// Final-answer variants on the direct step escape instead
// of being delivered: trailing punctuation, backticks,
// lower case.
func TestSentinelLeak1345FinalVariantsEscape(t *testing.T) {
	for _, variant := range []string{"ORION_NEEDS_TOOLS.", "`ORION_NEEDS_TOOLS`", "orion_needs_tools", "  ORION_NEEDS_TOOLS\n"} {
		agent, _, _, prov, _ := skillTestAgent(t)
		prov.chatFn = func(call int, req model.ChatRequest) (*model.ChatResponse, error) {
			if call == 1 {
				return textResponse(variant), nil
			}
			return textResponse("ESCAPED-1345"), nil
		}
		out, err := agent.Run(context.Background(), "play")
		if err != nil {
			t.Fatalf("variant %q: Run: %v", variant, err)
		}
		if out != "ESCAPED-1345" {
			t.Fatalf("variant %q: out = %q, want escape then answer", variant, out)
		}
	}
}

// A sentinel repeated on the escape step (directPending
// already consumed) must not become the final answer; the
// turn recovers with one more bounded escape.
func TestSentinelLeak1345RepeatedOnEscapeStep(t *testing.T) {
	agent, _, _, prov, _ := skillTestAgent(t)
	prov.chatFn = func(call int, req model.ChatRequest) (*model.ChatResponse, error) {
		if call <= 2 {
			return textResponse("ORION_NEEDS_TOOLS"), nil
		}
		return textResponse("RECOVERED-1345"), nil
	}
	out, err := agent.Run(context.Background(), "play")
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if out != "RECOVERED-1345" {
		t.Fatalf("out = %q, want recovered answer, sentinel never final", out)
	}
}

// Partial summaries (max-steps / ceiling / provider-error
// delivery) render assistant and tool text: the sentinel
// in either is scrubbed, surrounding findings kept.
func TestSentinelLeak1345PartialSummaryScrubbed(t *testing.T) {
	msgs := []model.Message{
		{Role: "user", Content: "play the song"},
		{Role: "assistant", Content: "ORION_NEEDS_TOOLS checking the library first"},
		{Role: "tool", Content: "result mentions ORION_NEEDS_TOOLS inside"},
	}
	summary := (&MaxStepsError{Messages: msgs}).PartialSummary()
	assertNoSentinel1345(t, "partial summary", summary)
	if !strings.Contains(summary, "checking the library") {
		t.Fatalf("summary = %q, want findings kept", summary)
	}
	provSummary := (&ProviderStepError{Messages: msgs}).PartialSummary()
	assertNoSentinel1345(t, "provider partial summary", provSummary)
}
