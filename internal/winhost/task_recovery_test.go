//go:build windows || orionpreview

package winhost

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/irfan/orion/internal/model"
)

type interruptedChatProvider struct{ n int }

func (p *interruptedChatProvider) Name() string { return "ollama" }
func (p *interruptedChatProvider) Chat(ctx context.Context, req model.ChatRequest) (*model.ChatResponse, error) {
	p.n++
	if p.n == 1 {
		return nil, errors.New("transient interruption")
	}
	return &model.ChatResponse{Message: model.Message{Role: "assistant", Content: "second completed"}, FinishReason: "stop"}, nil
}
func (p *interruptedChatProvider) Stream(ctx context.Context, req model.ChatRequest, fn func(string) error) (*model.ChatResponse, error) {
	return p.Chat(ctx, req)
}
func TestChatContinuesAfterProviderError(t *testing.T) {
	for _, daemon := range []bool{true, false} {
		input := "first\nsecond\n/quit\n"
		mode := "chat"
		if daemon {
			input = `{"id":"a","prompt":"first"}
{"id":"b","prompt":"second"}
`
			mode = "stdio"
		}
		var out bytes.Buffer
		h := fixture(input, &out)
		h.interactive = !daemon
		p := &interruptedChatProvider{}
		h.provider = func(_ model.ProviderConfig) (model.Provider, error) { return p, nil }
		err := h.run(t.Context(), daemon, []string{mode})
		t.Logf("mode=%s calls=%d terminal_error=%v delivered_second=%v", mode, p.n, err, strings.Contains(out.String(), "second completed"))
		if p.n < 2 || !strings.Contains(out.String(), "second completed") {
			t.Error("turn error ended session before second prompt")
		}
	}
}
