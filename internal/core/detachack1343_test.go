package core

// detachack1343: the direct-lane escape must be visible to
// surfaces. greet1341 suppressed messaging detach by shape,
// but an escaped turn (sentinel / detour / real tool call)
// is normal tool-lane work and a slow one must get its one
// background ack. Core therefore emits EventDirectEscape1343
// exactly once at the escape decision; a direct answer
// emits it zero times.

import (
	"context"
	"testing"

	"github.com/irfan/orion/internal/model"
)

func TestDetachAck1343EscapeEventOnce(t *testing.T) {
	cases := []struct {
		name  string
		input string
		chat  func(call int, req model.ChatRequest) (*model.ChatResponse, error)
		want  int
	}{
		{
			name:  "sentinel escape",
			input: "play",
			chat: func(call int, req model.ChatRequest) (*model.ChatResponse, error) {
				if call == 1 {
					return textResponse("ORION_NEEDS_TOOLS"), nil
				}
				return textResponse("ESCAPED-1343"), nil
			},
			want: 1,
		},
		{
			name:  "detour escape",
			input: "hi",
			chat: func(call int, req model.ChatRequest) (*model.ChatResponse, error) {
				if call == 1 {
					return toolCallResponse("c1", "skill", `{"name":"adder","task":"reply to user"}`), nil
				}
				return textResponse("AFTER-DETOUR-1343"), nil
			},
			want: 1,
		},
		{
			name:  "real tool call escape",
			input: "play",
			chat: func(call int, req model.ChatRequest) (*model.ChatResponse, error) {
				if call == 1 {
					return toolCallResponse("c1", "calculator", `{"text":"2+2"}`), nil
				}
				return textResponse("ACTED-1343"), nil
			},
			want: 1,
		},
		{
			name:  "direct answer",
			input: "hi",
			chat: func(call int, req model.ChatRequest) (*model.ChatResponse, error) {
				return textResponse("DIRECT-1343"), nil
			},
			want: 0,
		},
		{
			name:  "normal turn no direct lane",
			input: "download the song please",
			chat: func(call int, req model.ChatRequest) (*model.ChatResponse, error) {
				return textResponse("NORMAL-1343"), nil
			},
			want: 0,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			agent, _, _, prov, _ := skillTestAgent(t)
			prov.chatFn = tc.chat
			escapes := 0
			out, err := agent.RunWithEventHandler(context.Background(), tc.input, func(ev ProgressEvent) {
				if ev.Kind == EventDirectEscape1343 {
					escapes++
				}
			})
			if err != nil {
				t.Fatalf("Run(%q): %v", tc.input, err)
			}
			if out == "" {
				t.Fatalf("Run(%q) returned empty reply", tc.input)
			}
			if escapes != tc.want {
				t.Fatalf("Run(%q): EventDirectEscape1343 count = %d, want %d", tc.input, escapes, tc.want)
			}
		})
	}
}
