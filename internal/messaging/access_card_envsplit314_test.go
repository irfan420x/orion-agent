package messaging

// r314 P0-4: the card must name the real env split — scrub stays
// for headless browser/desktop/hooks/MCP; shell/code and apps
// launched in full get the owner's env (r305). The old line
// claimed launch stayed scrubbed, false since r305.

import (
	"strings"
	"testing"

	"github.com/irfan/orion/internal/accessmode"
)

func TestAccessCardEnvSplitTruth314(t *testing.T) {
	text := accessCardText(accessmode.Full, "")
	if !strings.Contains(text, "env scrub stays for headless browser/desktop/hooks/MCP (shell/code and apps launched in full get your env)") {
		t.Errorf("card env line not truthful:\n%s", text)
	}
	if strings.Contains(text, "browser/launch/desktop") {
		t.Errorf("card still claims launch stays scrubbed:\n%s", text)
	}
}
