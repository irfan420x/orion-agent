package model

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
)

// F31: streaming tool-call fragments must be joined by present index
// AND ID. A missing index is not index 0, same-index/different-ID
// fragments are different calls, and ambiguous or incomplete JSON
// (including a stream cut mid-call) must never reach execution.

func streamF31(t *testing.T, lines ...string) *ChatResponse {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		for _, line := range lines {
			fmt.Fprint(w, line)
		}
	}))
	defer srv.Close()
	resp, err := mustProvider(t, "openai", srv.URL).Stream(context.Background(), sampleRequest(), func(string) error { return nil })
	if err != nil {
		t.Fatalf("Stream: %v", err)
	}
	if resp == nil {
		t.Fatal("Stream response is nil")
	}
	return resp
}

const f31Finish = "data: {\"choices\":[{\"delta\":{},\"finish_reason\":\"tool_calls\"}]}\n\ndata: [DONE]\n\n"
const f31Content = "data: {\"choices\":[{\"delta\":{\"content\":\"hi\"},\"finish_reason\":null}]}\n\n"

// Acceptance: a,b,b with no index anywhere => two valid calls; the
// second b fragment joins b by ID, not a.
func TestF31StreamNoIndexABBTwoCalls(t *testing.T) {
	resp := streamF31(t,
		"data: {\"choices\":[{\"delta\":{\"tool_calls\":[{\"id\":\"a\",\"type\":\"function\",\"function\":{\"name\":\"fa\",\"arguments\":\"{\\\"x\\\":1}\"}}]},\"finish_reason\":null}]}\n\n",
		"data: {\"choices\":[{\"delta\":{\"tool_calls\":[{\"id\":\"b\",\"type\":\"function\",\"function\":{\"name\":\"fb\",\"arguments\":\"{\\\"y\\\":\"}}]},\"finish_reason\":null}]}\n\n",
		"data: {\"choices\":[{\"delta\":{\"tool_calls\":[{\"id\":\"b\",\"function\":{\"arguments\":\"2}\"}}]},\"finish_reason\":null}]}\n\n",
		f31Finish,
	)
	if len(resp.Message.ToolCalls) != 2 {
		t.Fatalf("ToolCalls = %+v, want 2", resp.Message.ToolCalls)
	}
	a, b := resp.Message.ToolCalls[0], resp.Message.ToolCalls[1]
	if a.ID != "a" || a.Name != "fa" || a.Arguments != `{"x":1}` {
		t.Fatalf("call a = %+v", a)
	}
	if b.ID != "b" || b.Name != "fb" || b.Arguments != `{"y":2}` {
		t.Fatalf("call b = %+v", b)
	}
}

// A missing index must not collapse into index 0.
func TestF31StreamMissingIndexIsNotZero(t *testing.T) {
	resp := streamF31(t,
		"data: {\"choices\":[{\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"a\",\"type\":\"function\",\"function\":{\"name\":\"fa\",\"arguments\":\"{\\\"x\\\":1}\"}}]},\"finish_reason\":null}]}\n\n",
		"data: {\"choices\":[{\"delta\":{\"tool_calls\":[{\"id\":\"b\",\"type\":\"function\",\"function\":{\"name\":\"fb\",\"arguments\":\"{\\\"y\\\":2}\"}}]},\"finish_reason\":null}]}\n\n",
		f31Finish,
	)
	if len(resp.Message.ToolCalls) != 2 {
		t.Fatalf("ToolCalls = %+v, want 2 (missing index != 0)", resp.Message.ToolCalls)
	}
	if resp.Message.ToolCalls[0].ID != "a" || resp.Message.ToolCalls[1].ID != "b" {
		t.Fatalf("ToolCalls = %+v, want a then b", resp.Message.ToolCalls)
	}
}

// Interleaving: same index, different IDs are different calls; ID
// fragments rejoin their own call.
func TestF31StreamInterleavedSameIndexDifferentIDs(t *testing.T) {
	resp := streamF31(t,
		"data: {\"choices\":[{\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"a\",\"type\":\"function\",\"function\":{\"name\":\"fa\",\"arguments\":\"{\\\"x\\\":\"}}]},\"finish_reason\":null}]}\n\n",
		"data: {\"choices\":[{\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"b\",\"type\":\"function\",\"function\":{\"name\":\"fb\",\"arguments\":\"{\\\"y\\\":2}\"}}]},\"finish_reason\":null}]}\n\n",
		"data: {\"choices\":[{\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"a\",\"function\":{\"arguments\":\"1}\"}}]},\"finish_reason\":null}]}\n\n",
		f31Finish,
	)
	if len(resp.Message.ToolCalls) != 2 {
		t.Fatalf("ToolCalls = %+v, want 2", resp.Message.ToolCalls)
	}
	a, b := resp.Message.ToolCalls[0], resp.Message.ToolCalls[1]
	if a.ID != "a" || a.Arguments != `{"x":1}` || b.ID != "b" || b.Arguments != `{"y":2}` {
		t.Fatalf("ToolCalls = %+v, want a={\"x\":1} b={\"y\":2}", resp.Message.ToolCalls)
	}
}

// Repeated same ID carrying a second complete object: joined by ID
// the arguments are not one JSON object — ambiguous, do not execute.
func TestF31StreamRepeatedSameIDNotExecuted(t *testing.T) {
	resp := streamF31(t,
		f31Content,
		"data: {\"choices\":[{\"delta\":{\"tool_calls\":[{\"id\":\"a\",\"type\":\"function\",\"function\":{\"name\":\"fa\",\"arguments\":\"{\\\"x\\\":1}\"}}]},\"finish_reason\":null}]}\n\n",
		"data: {\"choices\":[{\"delta\":{\"tool_calls\":[{\"id\":\"a\",\"type\":\"function\",\"function\":{\"name\":\"fa\",\"arguments\":\"{\\\"y\\\":2}\"}}]},\"finish_reason\":null}]}\n\n",
		f31Finish,
	)
	if len(resp.Message.ToolCalls) != 0 {
		t.Fatalf("ToolCalls = %+v, want none executed (repeated ID, ambiguous JSON)", resp.Message.ToolCalls)
	}
	if resp.Message.Content != "hi" {
		t.Fatalf("Content = %q, want hi preserved", resp.Message.Content)
	}
}

// Incomplete JSON at a clean stream end must not execute.
func TestF31StreamIncompleteJSONNotExecuted(t *testing.T) {
	resp := streamF31(t,
		f31Content,
		"data: {\"choices\":[{\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"a\",\"type\":\"function\",\"function\":{\"name\":\"fa\",\"arguments\":\"{\\\"x\\\":\"}}]},\"finish_reason\":null}]}\n\n",
		f31Finish,
	)
	if len(resp.Message.ToolCalls) != 0 {
		t.Fatalf("ToolCalls = %+v, want none (incomplete JSON)", resp.Message.ToolCalls)
	}
}

// Stream cut mid-call (no finish_reason, no [DONE]): the truncated
// call must not execute; finish stays stream_truncated.
func TestF31StreamCutMidCallNotExecuted(t *testing.T) {
	resp := streamF31(t,
		f31Content,
		"data: {\"choices\":[{\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"a\",\"type\":\"function\",\"function\":{\"name\":\"fa\",\"arguments\":\"{\\\"x\\\":\"}}]},\"finish_reason\":null}]}\n\n",
	)
	if resp.FinishReason != finishStreamTruncated608 {
		t.Fatalf("FinishReason = %q, want %q", resp.FinishReason, finishStreamTruncated608)
	}
	if len(resp.Message.ToolCalls) != 0 {
		t.Fatalf("ToolCalls = %+v, want none (truncated stream)", resp.Message.ToolCalls)
	}
}

// Stream cut after a complete-looking call but before any terminal
// marker: still truncated — the call may have had more fragments.
func TestF31StreamCutAfterCompleteCallNotExecuted(t *testing.T) {
	resp := streamF31(t,
		f31Content,
		"data: {\"choices\":[{\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"a\",\"type\":\"function\",\"function\":{\"name\":\"fa\",\"arguments\":\"{\\\"x\\\":1}\"}}]},\"finish_reason\":null}]}\n\n",
	)
	if resp.FinishReason != finishStreamTruncated608 {
		t.Fatalf("FinishReason = %q, want %q", resp.FinishReason, finishStreamTruncated608)
	}
	if len(resp.Message.ToolCalls) != 0 {
		t.Fatalf("ToolCalls = %+v, want none (truncated stream)", resp.Message.ToolCalls)
	}
}

// A bare fragment (no index, no ID) with two candidate calls is
// ambiguous: neither candidate may execute.
func TestF31StreamAmbiguousBareFragmentStopsExecution(t *testing.T) {
	resp := streamF31(t,
		f31Content,
		"data: {\"choices\":[{\"delta\":{\"tool_calls\":[{\"id\":\"a\",\"type\":\"function\",\"function\":{\"name\":\"fa\",\"arguments\":\"{\\\"x\\\":1}\"}}]},\"finish_reason\":null}]}\n\n",
		"data: {\"choices\":[{\"delta\":{\"tool_calls\":[{\"id\":\"b\",\"type\":\"function\",\"function\":{\"name\":\"fb\",\"arguments\":\"{\\\"y\\\":2}\"}}]},\"finish_reason\":null}]}\n\n",
		"data: {\"choices\":[{\"delta\":{\"tool_calls\":[{\"function\":{\"arguments\":\"}\"}}]},\"finish_reason\":null}]}\n\n",
		f31Finish,
	)
	if len(resp.Message.ToolCalls) != 0 {
		t.Fatalf("ToolCalls = %+v, want none (ambiguous fragment)", resp.Message.ToolCalls)
	}
}
