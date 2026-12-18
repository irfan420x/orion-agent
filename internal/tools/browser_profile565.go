package tools

// r565 chromeprofile565: real-Chrome-first channel detection
// and a persistent Orion-owned Chrome profile for the headless
// extract path (CDP-humanize direction, relay 69bf7807).
//
// Root cause: candidates were chromium-first and every extract
// used a throwaway MkdirTemp profile removed on cleanup, so
// each visit was a first visit from a non-Chrome channel.
//
// Honesty bounds: only google-chrome* is channel "chrome";
// chromium/brave/edge fallbacks are named as themselves, never
// claimed as Chrome. The persistent profile is Orion's own
// (~/.cache/orion/chrome-profile) — never the operator's real
// Chrome profile, so no operator login state is touched; site
// cookies set during extracts persist across calls.

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

// browserExtractMu565 serializes headless extracts: one shared
// user-data-dir means Chrome's singleton lock would hand a
// concurrent launch off to the running instance and its
// DevTools port would never open. Tradeoff, stated plainly:
// extracts no longer run concurrently.
var browserExtractMu565 sync.Mutex

// browserChannel565 classifies a resolved browser binary by
// base name. Exact names only: google-chrome-helper is not
// Chrome.
func browserChannel565(binary string) string {
	switch filepath.Base(strings.TrimSpace(binary)) {
	case "google-chrome", "google-chrome-stable":
		return "chrome"
	case "chromium", "chromium-browser":
		return "chromium"
	case "brave", "brave-browser", "brave-browser-stable":
		return "brave"
	case "microsoft-edge", "microsoft-edge-stable":
		return "edge"
	default:
		return "other"
	}
}

// persistentBrowserProfileDir565 returns Orion's persistent
// Chrome profile dir under the user cache dir (0700), creating
// it on first use and keeping its contents across calls. The
// cache dir is inside HOME, which snap and non-snap browsers
// both see (the /tmp private-snap lesson, 2026-12-11).
//
// Fail-closed: a symlinked or non-directory profile path is
// refused, never followed. A stale DevToolsActivePort from the
// previous run is removed so launchBrowser cannot dial a dead
// port before the new browser writes the file. Callers must
// hold browserExtractMu565.
func persistentBrowserProfileDir565() (string, error) {
	cache, err := os.UserCacheDir()
	if err != nil || cache == "" {
		return "", fmt.Errorf("browser profile dir: no user cache dir: %v", err)
	}
	base := filepath.Join(cache, "orion")
	if err := os.MkdirAll(base, 0o700); err != nil {
		return "", fmt.Errorf("browser profile dir: %w", err)
	}
	dir := filepath.Join(base, "chrome-profile")
	if info, err := os.Lstat(dir); err == nil {
		if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			return "", fmt.Errorf("browser profile dir: %q is not a plain directory; refusing to use it", dir)
		}
	} else if !os.IsNotExist(err) {
		return "", fmt.Errorf("browser profile dir: %w", err)
	} else if err := os.Mkdir(dir, 0o700); err != nil {
		return "", fmt.Errorf("browser profile dir: %w", err)
	}
	// fd-bound NOFOLLOW chmod (statecap28 r277 pattern): path
	// Chmod would follow a symlink swapped onto the dir.
	if err := chmodPlainDirNoFollow(dir, 0o700); err != nil {
		return "", fmt.Errorf("browser profile dir: %w", err)
	}
	if err := os.Remove(filepath.Join(dir, "DevToolsActivePort")); err != nil && !os.IsNotExist(err) {
		return "", fmt.Errorf("browser profile dir: clear stale DevToolsActivePort: %w", err)
	}
	return dir, nil
}
