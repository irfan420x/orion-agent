package tools

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func TestBrowserInputGuardInterruptions(t *testing.T) {
	t.Run("hover changes target", func(t *testing.T) {
		f := newFakeBiDi(t)
		f.refusePress = true
		f.evalReply = `{"ok":true,"trustedProbe312":true,"x":100,"y":20,"vw":800,"vh":600}`
		_, err := sessionTool(f.port(t)).Execute(context.Background(), json.RawMessage(`{"action":"click","selector":"#item","expect_origin":"https://example.com","wait_ms":0}`))
		if err == nil || strings.Contains(f.allParams(), `"pointerDown"`) || !strings.Contains(f.allParams(), "orion-pre-press") {
			t.Fatal("wrong target pressed or guard missing", err)
		}
	})
	t.Run("focus moved", func(t *testing.T) {
		f := newFakeBiDi(t)
		keys := 1
		f.allowKeys = &keys
		f.evalReply = `{"ok":true,"trustedProbe564":true,"selector":"#q"}`
		_, err := sessionTool(f.port(t)).Execute(context.Background(), json.RawMessage(`{"action":"type","selector":"#q","value":"abc","expect_origin":"https://example.com","wait_ms":0}`))
		if err == nil || strings.Count(f.allParams(), `"keyDown"`) != 1 {
			t.Fatal("input continued after focus moved", err)
		}
	})
}
