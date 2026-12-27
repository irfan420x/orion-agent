package core

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log"
	"strings"
	"testing"

	"github.com/irfan/orion/internal/model"
	"github.com/irfan/orion/internal/tools"
)

// F30: reasoning_content rides the in-flight messages of ONE turn
// (so the next provider request of that turn can echo it to an
// adapter that requires it) and nowhere else: not the recorded
// history, not the transcript, not the log, not the next turn.

func f30ReasoningOf(req model.ChatRequest) []string {
	var out []string
	for _, m := range req.Messages {
		if m.ReasoningContent != "" || m.ReasoningContentPresent {
			out = append(out, m.ReasoningContent)
		}
	}
	return out
}

func TestF30ReasoningSameTurnOnly(t *testing.T) {
	reg := tools.NewRegistry()
	if err := reg.Register(&echoTool{}); err != nil {
		t.Fatal(err)
	}
	var secondReq, thirdReq, nextTurnReq model.ChatRequest
	prov := &fakeProvider{chatFn: func(call int, req model.ChatRequest) (*model.ChatResponse, error) {
		switch call {
		case 1:
			res := toolCallResponse("c1", "calculator", `{"text":"hi"}`)
			res.Message.ReasoningContent = "f30-reasoning-one"
			res.Message.ReasoningContentPresent = true
			return res, nil
		case 2:
			secondReq = req
			res := toolCallResponse("c2", "calculator", `{"text":"again"}`)
			res.Message.ReasoningContent = "f30-reasoning-two"
			res.Message.ReasoningContentPresent = true
			return res, nil
		case 3:
			thirdReq = req
			res := textResponse("done")
			res.Message.ReasoningContent = "f30-reasoning-final"
			res.Message.ReasoningContentPresent = true
			return res, nil
		default:
			nextTurnReq = req
			return textResponse("next turn answer"), nil
		}
	}}
	mem := newFakeStore()
	a := newTestAgent(t, testConfig(5), prov, reg, mem)
	sink := &fakeTranscriptSink{}
	a.SetTranscript(sink)
	var logBuf bytes.Buffer
	a.SetLogger(log.New(&logBuf, "", 0))

	out, err := a.Run(context.Background(), "say hi via echo")
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if out != "done" {
		t.Fatalf("Run = %q, want done", out)
	}
	// Same turn: request 2 echoes step 1's reasoning on its
	// assistant tool-call message; request 3 carries both steps'.
	if got := f30ReasoningOf(secondReq); len(got) != 1 || got[0] != "f30-reasoning-one" {
		t.Errorf("second request reasoning = %q, want [f30-reasoning-one]", got)
	}
	if got := f30ReasoningOf(thirdReq); len(got) != 2 || got[0] != "f30-reasoning-one" || got[1] != "f30-reasoning-two" {
		t.Errorf("third request reasoning = %q, want [f30-reasoning-one f30-reasoning-two]", got)
	}
	// Persistent history and transcript: stripped copies only.
	for _, m := range mem.allMessages() {
		if m.ReasoningContent != "" || m.ReasoningContentPresent {
			t.Errorf("recorded history carries reasoning: %+v", m)
		}
	}
	sink.mu.Lock()
	transcript := append([]model.Message(nil), sink.messages...)
	sink.mu.Unlock()
	for _, m := range transcript {
		if m.ReasoningContent != "" || m.ReasoningContentPresent {
			t.Errorf("transcript carries reasoning: %+v", m)
		}
	}
	if raw, err := json.Marshal(mem.allMessages()); err != nil || strings.Contains(string(raw), "f30-reasoning") {
		t.Errorf("serialised history carries reasoning (err %v): %s", err, raw)
	}
	if strings.Contains(logBuf.String(), "f30-reasoning") {
		t.Errorf("log carries reasoning: %s", logBuf.String())
	}
	// Next turn: history reloads stripped, so no request of the
	// new turn carries any of it (including the final answer's).
	if _, err := a.Run(context.Background(), "hello again"); err != nil {
		t.Fatalf("second Run: %v", err)
	}
	if got := f30ReasoningOf(nextTurnReq); len(got) != 0 {
		t.Errorf("next-turn request reasoning = %q, want none", got)
	}
	if strings.Contains(logBuf.String(), "f30-reasoning") {
		t.Errorf("log carries reasoning after next turn: %s", logBuf.String())
	}
}

// TestF30ReasoningStrippedFromErrorTranscript: a turn that stops
// on the step budget hands its transcript to callers for partial
// delivery — that copy must not carry reasoning either.
func TestF30ReasoningStrippedFromErrorTranscript(t *testing.T) {
	reg := tools.NewRegistry()
	if err := reg.Register(&echoTool{}); err != nil {
		t.Fatal(err)
	}
	prov := &fakeProvider{chatFn: func(_ int, _ model.ChatRequest) (*model.ChatResponse, error) {
		res := toolCallResponse("c1", "calculator", `{"text":"x"}`)
		res.Message.ReasoningContent = "f30-reasoning-secret"
		res.Message.ReasoningContentPresent = true
		return res, nil
	}}
	mem := newFakeStore()
	a := newTestAgent(t, testConfig(1), prov, reg, mem)
	_, err := a.Run(context.Background(), "loop forever")
	var maxErr *MaxStepsError
	if !errors.As(err, &maxErr) {
		t.Fatalf("error = %v (%T), want *MaxStepsError", err, err)
	}
	for _, m := range maxErr.Messages {
		if m.ReasoningContent != "" || m.ReasoningContentPresent {
			t.Errorf("MaxStepsError.Messages carries reasoning: %+v", m)
		}
	}
	for _, m := range maxErr.Transcript() {
		if m.ReasoningContent != "" || m.ReasoningContentPresent {
			t.Errorf("MaxStepsError.Transcript carries reasoning: %+v", m)
		}
	}
	if strings.Contains(maxErr.PartialSummary(), "f30-reasoning") {
		t.Errorf("PartialSummary carries reasoning: %q", maxErr.PartialSummary())
	}
	for _, m := range mem.allMessages() {
		if m.ReasoningContent != "" || m.ReasoningContentPresent {
			t.Errorf("recorded history carries reasoning: %+v", m)
		}
	}
}
