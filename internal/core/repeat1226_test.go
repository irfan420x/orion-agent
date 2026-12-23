package core

// r1226 repeat-key evasion class (Vega repeat1219 verdict
// residual 2, probe-proven): r1219 strips the exact field
// "timeout_seconds" from the shell_exec/code_exec repeat
// key, but Go struct unmarshal matches JSON keys
// case-insensitively and ignores unknown fields (no
// DisallowUnknownFields on tool args), so the tool honours
// "Timeout_Seconds"/"Command" and ignores junk fields
// while the key still varied on both. A model varying
// either evaded the armed identical-success count exactly
// as timeout_seconds did in song1218. The key must cover
// only the schema-known semantic fields, matched
// case-insensitively: command for shell_exec,
// language/code/stdin for code_exec (stdin is semantic).
// Same seam as repeat1219_test.go (Agent.Run, scripted
// provider, stubs).

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/irfan/orion/internal/model"
	"github.com/irfan/orion/internal/permissions"
)

func TestRepeat1226CaseAndJunkFieldsDoNotEvadeKey(t *testing.T) {
	t.Run("shell case-variant and junk fields stub then trip", func(t *testing.T) {
		shell := &dedupStubTool{name: "shell_exec", size: 20, class: permissions.ClassDestructive}
		call := func(id, args string) model.ToolCall {
			return model.ToolCall{ID: id, Name: "shell_exec", Arguments: args}
		}
		a, mem := dedupAgent(t, stepProvider(
			call("1", `{"command":"ls -lh song.mp3 && file song.mp3"}`),
			call("2", `{"Command":"ls -lh song.mp3 && file song.mp3","junk":1}`),
			call("3", `{"command":"ls -lh song.mp3 && file song.mp3","Timeout_Seconds":120,"other":"x"}`),
			call("4", `{"COMMAND":"ls -lh song.mp3 && file song.mp3"}`),
			call("5", `{"command":"ls -lh song.mp3 && file song.mp3"}`),
		), shell)
		_, err := a.Run(context.Background(), "download the song")
		var loopErr *FailLoopError
		if !errors.As(err, &loopErr) || !loopErr.RepeatSuccess1182 {
			t.Fatalf("err = %v (%T), want RepeatSuccess1182 FailLoopError", err, err)
		}
		if got := shell.calls.Load(); got != 2 {
			t.Fatalf("shell_exec executed %d times, want 2 (case/junk-varied repeats stubbed/refused)", got)
		}
		_, texts := toolMessageBytes(mem)
		if len(texts) != 4 {
			t.Fatalf("tool results = %d, want 4 (5th never requested)", len(texts))
		}
		if !strings.Contains(texts[2], "unchanged") || !strings.Contains(texts[2], "Do not repeat") {
			t.Fatalf("3rd result (case-variant timeout + junk) = %q, want steer stub", texts[2])
		}
	})

	t.Run("code_exec stdin stays semantic, junk does not", func(t *testing.T) {
		code := &dedupStubTool{name: "code_exec", size: 20, class: permissions.ClassDestructive}
		call := func(id, args string) model.ToolCall {
			return model.ToolCall{ID: id, Name: "code_exec", Arguments: args}
		}
		a, _ := dedupAgent(t, stepProvider(
			call("1", `{"language":"python","code":"print(1)","stdin":"a"}`),
			call("2", `{"Language":"python","Code":"print(1)","Stdin":"a","junk":true}`),
			call("3", `{"language":"python","code":"print(1)","stdin":"b","Timeout_Seconds":10}`),
		), code)
		out, err := a.Run(context.Background(), "run it")
		if err != nil || out != "done" {
			t.Fatalf("Run = %q, %v; want done, nil (different stdin is a different call)", out, err)
		}
		if got := code.calls.Load(); got != 3 {
			t.Fatalf("code_exec executed %d times, want 3", got)
		}
	})
}
