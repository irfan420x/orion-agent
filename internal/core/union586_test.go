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
// winStateSteer587, computer steer yields to both. Updated
// r1175 dlopen1175: dlOpenSteer865 leg present and every steer
// below it yields to it (computer also yields to bright894/
// netToggle899); pin strings are the exact current guards and
// full-line comments are stripped before counting, so the pin
// cannot pass on a comment mention.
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
	var code []string
	for _, line := range strings.Split(string(b), "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "//") {
			continue
		}
		code = append(code, line)
	}
	s := strings.Join(code, "\n")
	for _, want := range []string{
		"turnState.armMediaChain583(input)",
		"mediaControlSteer581 := !mediaSteer580 && a.preRevealMediaControl581(input)",
		"} else if browserSteer561 && !mediaSteer580 && !mediaControlSteer581 && !winStateSteer587 {",
		"dlOpenSteer865 := a.preRevealDlOpen865(input)",
		"if dlOpenSteer865 && !mediaSteer580 && !mediaControlSteer581 && !winStateSteer587 && !browserSteer561 {",
		"if appLaunchSteer582 && !dlOpenSteer865 && !mediaSteer580 && !mediaControlSteer581 && !winStateSteer587 && !browserSteer561 {",
		"winCloseSteer585 := a.preRevealWinClose585(input)",
		"if winCloseSteer585 && !dlOpenSteer865 && !mediaSteer580 && !mediaControlSteer581 && !winStateSteer587 && !browserSteer561 && !appLaunchSteer582 {",
		"appInputSteer588 := a.preRevealAppInput588(input)",
		"if appInputSteer588 && !dlOpenSteer865 && !mediaSteer580 && !mediaControlSteer581 && !winStateSteer587 && !browserSteer561 && !appLaunchSteer582 && !winCloseSteer585 {",
		"if a.preRevealComputerUse561(input) && !dlOpenSteer865 && !browserSteer561 && !mediaSteer580 && !mediaControlSteer581 && !winStateSteer587 && !appLaunchSteer582 && !winCloseSteer585 && !appInputSteer588 && !brightSteer894 && !netToggleSteer899 && !turnState.shot549.armed {",
	} {
		if n := strings.Count(s, want); n != 1 {
			t.Errorf("agent.go has %d of %q, want exactly 1 (leg dropped/duplicated?)", n, want)
		}
	}
}
