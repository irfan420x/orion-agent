package core

import (
	"os"
	"strings"
	"testing"
)

// r586 union586: mediacontrol581 + winclose585 union on main
// a69515d3. The two intents must stay disjoint (media bondho
// owned by mediacontrol, window/app bondho by winclose) and
// agent.go must carry BOTH guard legs hunk-level: browser,
// appLaunch and winClose steers yield to mediaControl, the
// computer steer yields to both, and the mediachain583 arm
// leg survives. A whole-file promotion dropping either leg
// fails this pin. Guard strings updated r587: every steer
// also yields to winStateSteer587 (winstate587.go). Updated
// r589 union: appInputSteer588 leg present, yields to
// winStateSteer587, computer steer yields to both.
func TestUnion586IntentDisjoint(t *testing.T) {
	media := []string{"gan ta bondho koro", "youtube e gan ta pause koro", "volume barhao"}
	win := []string{"window ta bondho koro", "calculator bondho koro", "app ta minimize koro"}
	for _, s := range media {
		if !mediaControlIntent581(s) || winCloseIntent585(s) {
			t.Errorf("media phrase %q: mediacontrol=%v winclose=%v, want true/false",
				s, mediaControlIntent581(s), winCloseIntent585(s))
		}
	}
	for _, s := range win {
		if mediaControlIntent581(s) || !winCloseIntent585(s) {
			t.Errorf("window phrase %q: mediacontrol=%v winclose=%v, want false/true",
				s, mediaControlIntent581(s), winCloseIntent585(s))
		}
	}
}

func TestUnion586AgentWiringPin(t *testing.T) {
	b, err := os.ReadFile("agent.go")
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	for _, want := range []string{
		"turnState.armMediaChain583(input)",
		"mediaControlSteer581 := !mediaSteer580 && a.preRevealMediaControl581(input)",
		"if browserSteer561 && !mediaSteer580 && !mediaControlSteer581 && !winStateSteer587 {",
		"if appLaunchSteer582 && !mediaSteer580 && !mediaControlSteer581 && !winStateSteer587 && !browserSteer561 {",
		"winCloseSteer585 := a.preRevealWinClose585(input)",
		"if winCloseSteer585 && !mediaSteer580 && !mediaControlSteer581 && !winStateSteer587 && !browserSteer561 && !appLaunchSteer582 {",
		"appInputSteer588 := a.preRevealAppInput588(input)",
		"if appInputSteer588 && !mediaSteer580 && !mediaControlSteer581 && !winStateSteer587 && !browserSteer561 && !appLaunchSteer582 && !winCloseSteer585 {",
		"if a.preRevealComputerUse561(input) && !browserSteer561 && !mediaSteer580 && !mediaControlSteer581 && !winStateSteer587 && !appLaunchSteer582 && !winCloseSteer585 && !appInputSteer588 && !turnState.shot549.armed {",
	} {
		if n := strings.Count(s, want); n != 1 {
			t.Errorf("agent.go has %d of %q, want exactly 1 (leg dropped/duplicated?)", n, want)
		}
	}
}
