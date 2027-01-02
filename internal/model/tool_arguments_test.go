package model

import "testing"

func TestToolCreditMatchesValidation(t *testing.T) {
	d := ToolDefinition{Name: "fixture", Parameters: map[string]any{"type": "object", "required": []string{"path"}, "properties": map[string]any{
		"path":       map[string]any{"type": "string"},
		"start_line": map[string]any{"type": "integer"},
		"items":      map[string]any{"type": "array", "items": map[string]any{"type": "string", "enum": []string{"ok"}}},
	}}}
	for raw, want := range map[string]bool{
		`{"path":"notes.txt","start_line":null}`: true,
		`{"path":"notes.txt","start_lne":3}`:     false,
		`{"path":"notes.txt","start_line":2.5}`:  false,
		`{"path":"notes.txt","items":["bad"]}`:   false,
		`{"path":"notes.txt","items":["ok"]}`:    true,
	} {
		if got := validPoolCalls([]ToolDefinition{d}, []ToolCall{{Name: d.Name, Arguments: raw}}); got != want {
			t.Errorf("pool %s: %v", raw, got)
		}
		if got := ValidateToolArguments(d, []byte(raw)) == nil; got != want {
			t.Errorf("validation %s: %v", raw, got)
		}
	}
}
