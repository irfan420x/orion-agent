package tools

import "strings"

// Launch accessibility env (r307 lane A, Lyra research 9c5e58cf
// §5: "launch recipe must set these, session env matters").
//
// Orion verifies what it launches through the AT-SPI tree
// (ground, launch window scan, post-click element re-check).
// An app that never registers on AT-SPI is invisible to all of
// them, and the model burns turns probing a window Orion itself
// made blind. Before this, no a11y var was ever set: the
// denylist scrub does not drop NO_AT_BRIDGE / QT_ACCESSIBILITY /
// GTK_A11Y, so a daemon env carrying NO_AT_BRIDGE=1,
// QT_ACCESSIBILITY=0 or GTK_A11Y=none passed straight to the
// launched child in BOTH access modes (full mode is os.Environ
// intact, r305), and absent vars were never added — Qt5 apps
// need QT_ACCESSIBILITY=1 as an explicit opt-in.
//
// normalizeLaunchA11yEnv is the one deliberate deviation from
// the r305 intact-env recipe, and it is narrow: exactly these
// three names, exactly these values, every other var untouched.
//   - NO_AT_BRIDGE is REMOVED, not set to 0: GTK checks the
//     variable's presence, so =0 would still disable the bridge.
//   - QT_ACCESSIBILITY=1 (Qt a11y opt-in).
//   - GTK_A11Y=atspi (explicit backend, overrides =none).
//
// Applied in launchEnvMode (children + query helpers) and again
// on the final child env after candidate extraEnv is appended,
// so a desktop Exec env-prefix (`env NO_AT_BRIDGE=1 app`)
// cannot re-disable AT-SPI. Idempotent. Names are matched
// exactly: a lowercase no_at_bridge is ignored by GTK/Qt and is
// left alone. No model-supplied value reaches here — the three
// values are constants (go-security-audit: no injection surface
// added; this only removes/overwrites three named entries).
//
// Covered since r315 (browser_a11y315b.go): direct
// Chromium-family launch candidates get
// --force-renderer-accessibility, and desktopChildEnvWith
// helper children are normalized here too. Named residuals:
// delegate/xdg-open/.desktop-Exec candidates get no switch
// (generic argv injection is unsafe; headless Chromium is
// CDP/DOM and needs no AT-SPI), and screenshot/ground helper
// sites still scrub-only until desktopenv300b promotes.
func normalizeLaunchA11yEnv(env []string) []string {
	out := make([]string, 0, len(env)+2)
	for _, kv := range env {
		key, _, _ := strings.Cut(kv, "=")
		switch key {
		case "NO_AT_BRIDGE", "QT_ACCESSIBILITY", "GTK_A11Y":
			continue
		}
		out = append(out, kv)
	}
	return append(out, "QT_ACCESSIBILITY=1", "GTK_A11Y=atspi")
}
