package core

import (
	"testing"

	"github.com/irfan/orion/internal/model"
	"github.com/irfan/orion/internal/tools"
)

func TestFreePoolHintStaysWithinToolTurn(t *testing.T) {
	const selected = "vendor/model:free"
	reg := tools.NewRegistry()
	if err := reg.Register(&echoTool{}); err != nil {
		t.Fatal(err)
	}
	p := &fakeProvider{chatFn: func(call int, req model.ChatRequest) (*model.ChatResponse, error) {
		want := ""
		if call == 2 {
			want = selected
		}
		if req.PreferredFreeModel != want {
			t.Errorf("step %d got model hint %q, want %q", call, req.PreferredFreeModel, want)
		}
		reply := textResponse("done")
		if call == 1 {
			reply = toolCallResponse("echo-1", "calculator", `{"text":"hi"}`)
		}
		reply.PoolModelID = selected
		reply.ServingModel = "wire-name"
		return reply, nil
	}}
	a := newTestAgent(t, testConfig(5), p, reg, newFakeStore())
	for _, q := range []string{"say hi via echo", "new task"} {
		if out, err := a.Run(t.Context(), q); err != nil || out != "done" {
			t.Fatalf("%q: %q %v", q, out, err)
		}
	}
	if p.calls() != 3 {
		t.Fatalf("calls=%d", p.calls())
	}
}
