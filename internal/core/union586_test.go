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
// computer steer yields to both. (F19 removed the
// mediachain583 arm leg; no deterministic chain is armed.) A whole-file promotion dropping either leg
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

// F23 part 1: the cascade wiring is gone — agent.go must
// carry none of the preReveal/steer legs or the media-chain
// arm. Behaviour replacement: TestF23NoSteerFirstStep.
func TestUnion586F23CascadeAbsent(t *testing.T) {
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
	for _, gone := range []string{
		"preRevealMediaPlay580", "preRevealMediaControl581",
		"preRevealWinState587", "preRevealBrowser379",
		"preRevealAccount654", "preRevealDlOpen865",
		"preRevealAppLaunch582", "preRevealWinClose585",
		"preRevealAppInput588", "preRevealDark900",
		"preRevealBrightness894", "preRevealNetToggle899",
		"preRevealComputerUse561", "armMediaChain583",
		"directSteer1341", "preRevealWeather663",
		"armScreenshot549", "extractChainSynth409",
	} {
		if strings.Contains(s, gone) {
			t.Errorf("agent.go still wires %q (F23 cascade leg)", gone)
		}
	}
}
