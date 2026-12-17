package tools

// Chromium renderer accessibility for direct launch candidates
// (r315 lane B, Vega P1-10; named residual in launch_a11y307.go).
//
// r307 normalized the a11y env of launched apps so they register
// on AT-SPI, but Chromium-family browsers additionally gate web
// content exposure behind --force-renderer-accessibility: without
// it the AT-SPI tree Orion verifies with (ground, post-click
// element re-check, launch window scan) sees a sparse shell and
// the model burns turns probing a browser Orion itself launched
// blind. urlCandidates' direct browser candidates are
// Orion-constructed argv (cmd from lookPath over a fixed name
// list, args=[raw]), so prepending one constant switch for
// Chromium-family names only is safe. Delegate candidates
// (xdg-open/gio/shell) and .desktop-Exec handler candidates are
// untouched: generic argv injection there is unsafe (residual
// stays named in launch_a11y307.go). Firefox-family and other
// engines do not take the switch and keep args=[raw] exactly.
//
// Honest limit: an already-running Chromium-family browser is
// single-instance — it forwards the URL to the running process
// and ignores the switch. The flag helps cold starts only; it
// never makes a running browser more visible, and nothing here
// claims otherwise.

var launchChromiumFamily = map[string]bool{
	"google-chrome": true, "google-chrome-stable": true,
	"chromium": true, "chromium-browser": true,
	"brave-browser": true, "brave-browser-stable": true,
	"vivaldi": true, "vivaldi-stable": true,
	"microsoft-edge": true, "microsoft-edge-stable": true,
	"thorium-browser": true, "thorium": true,
	"opera": true,
}

// launchBrowserCandidateArgs is the argv for one direct browser
// candidate: Chromium-family names get the renderer-accessibility
// switch before the URL, every other name gets the URL alone.
func launchBrowserCandidateArgs(name, raw string) []string {
	if launchChromiumFamily[name] {
		return []string{"--force-renderer-accessibility", raw}
	}
	return []string{raw}
}
