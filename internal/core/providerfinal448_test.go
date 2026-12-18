package core

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/irfan/orion/internal/model"
	"github.com/irfan/orion/internal/tools"
)

// r448 (Atlas 3bcc0485): chain correct, 9,223 tokens, provider 400
// on the tool-free final — title evidence in hand was discarded
// because the provider-error path returned a bare error with no
// transcript/PartialSummary (unlike ceiling/max-steps). 400 is
// FailoverNone, so no failover rescues it either.

func provider400() error {
	return &model.APIError{Status: 400, Body: "bad request"}
}

func TestProviderFinalErrorCarriesPartialFindings448(t *testing.T) {
	reg := tools.NewRegistry()
	if err := reg.Register(&echoTool{}); err != nil {
		t.Fatal(err)
	}
	prov := &fakeProvider{
		chatFn: func(call int, req model.ChatRequest) (*model.ChatResponse, error) {
			if call == 1 {
				return toolCallResponse("call-1", "calculator", `{"text":"Title: orion agent at DuckDuckGo"}`), nil
			}
			return nil, provider400()
		},
	}
	a := newTestAgent(t, testConfig(6), prov, reg, newFakeStore())
	_, err := a.Run(context.Background(), "search orion agent and tell me the title")
	if err == nil {
		t.Fatal("Run succeeded, want provider error")
	}
	var perr *ProviderStepError
	if !errors.As(err, &perr) {
		t.Fatalf("err = %T %v, want *ProviderStepError carrying partial findings", err, err)
	}
	if summary := perr.PartialSummary(); !strings.Contains(summary, "Title: orion agent at DuckDuckGo") {
		t.Fatalf("PartialSummary = %q, want title evidence delivered", summary)
	}
	var apiErr *model.APIError
	if !errors.As(err, &apiErr) || apiErr.Status != 400 {
		t.Fatalf("cause chain lost the 400: %v", err)
	}
}

func TestProviderErrorNoEvidenceStaysBare448(t *testing.T) {
	reg := tools.NewRegistry()
	if err := reg.Register(&echoTool{}); err != nil {
		t.Fatal(err)
	}
	prov := &fakeProvider{
		chatFn: func(call int, req model.ChatRequest) (*model.ChatResponse, error) {
			return nil, provider400()
		},
	}
	a := newTestAgent(t, testConfig(6), prov, reg, newFakeStore())
	_, err := a.Run(context.Background(), "hello")
	if err == nil {
		t.Fatal("Run succeeded, want provider error")
	}
	var perr *ProviderStepError
	if errors.As(err, &perr) {
		t.Fatalf("no-evidence failure wrapped as ProviderStepError: %v", err)
	}
	if !strings.Contains(err.Error(), "provider call at step 1") {
		t.Fatalf("err = %v, want today's bare step error unchanged", err)
	}
}

func TestProviderStepErrorSummaryKeepsLatestToolResult448(t *testing.T) {
	perr := &ProviderStepError{Messages: []model.Message{
		{Role: "user", Content: "search orion agent"},
		{Role: "assistant", Content: "Searching now.", ToolCalls: []model.ToolCall{{ID: "c1", Name: "browser", Arguments: `{}`}}},
		{Role: "tool", Content: "Title: orion agent at DuckDuckGo\nAuthorization: Token abcdefgh1234secret"},
	}}
	summary := perr.PartialSummary()
	if !strings.Contains(summary, "Title: orion agent at DuckDuckGo") {
		t.Fatalf("PartialSummary = %q, want latest tool result even with preamble", summary)
	}
	if strings.Contains(summary, "abcdefgh1234secret") {
		t.Fatalf("PartialSummary leaks secret: %q", summary)
	}
}
