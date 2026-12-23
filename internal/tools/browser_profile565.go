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
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/irfan/orion/internal/filelock"
)

// browserExtractMu565 serializes headless extracts: one shared
// user-data-dir means Chrome's singleton lock would hand a
// concurrent launch off to the running instance and its
// DevTools port would never open. Tradeoff, stated plainly:
// extracts no longer run concurrently.
var browserExtractMu565 = make(chan struct{}, 1)

// Acquire both the cancellable in-process queue and the cross-process
// profile lock before touching DevToolsActivePort. CLI and daemon can
// otherwise launch against the same persistent user-data directory.
func lockBrowserExtract565(ctx context.Context) (func(), error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	select {
	case browserExtractMu565 <- struct{}{}:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	unlock := func() { <-browserExtractMu565 }
	if err := ctx.Err(); err != nil {
		unlock()
		return nil, err
	}
	cache, err := os.UserCacheDir()
	if err != nil || cache == "" {
		unlock()
		return nil, fmt.Errorf("browser profile dir: no user cache dir: %v", err)
	}
	base := filepath.Join(cache, "orion")
	if err := ensureBrowserProfileBase1310(base); err != nil {
		unlock()
		return nil, err
	}
	// Use the remaining outer timeout rather than creating another budget.
	timeout := 60 * time.Second
	if deadline, ok := ctx.Deadline(); ok {
		timeout = time.Until(deadline)
	}
	lock, err := filelock.AcquireTimeout(ctx, filepath.Join(base, "chrome-profile"), timeout)
	if err != nil {
		unlock()
		return nil, err
	}
	release := func() { lock.Release(); unlock() }
	if err := ctx.Err(); err != nil {
		release()
		return nil, err
	}
	return release, nil
}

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

// ensureBrowserProfileBase1310 creates the app-constructed cache
// base (<cache>/orion, 0700) fail-closed: a symlinked or
// non-directory FINAL component is refused, never followed —
// MkdirAll alone no-ops on a planted symlink there and the
// profile dir + lock file would land in the link target outside
// the cache dir. Symlinked ancestors (the operator-configured
// cache dir itself) stay allowed; absent base is created.
// Checked pre+post MkdirAll (1267-1309 saver pattern); the
// check->use TOCTOU window is the known residual of that class.
func ensureBrowserProfileBase1310(base string) error {
	// defclean1314: Clean first — Lstat("link/")/Lstat("link/.")
	// report the target dir, skipping the profilebase1310 refusal.
	base = filepath.Clean(base)
	check := func() error {
		info, err := os.Lstat(base)
		if err != nil {
			if os.IsNotExist(err) {
				return nil
			}
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			return fmt.Errorf("browser profile base: %q is not a plain directory; refusing to use it", base)
		}
		return nil
	}
	if err := check(); err != nil {
		return err
	}
	if err := os.MkdirAll(base, 0o700); err != nil {
		return err
	}
	return check()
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
// hold lockBrowserExtract565.
func persistentBrowserProfileDir565() (string, error) {
	cache, err := os.UserCacheDir()
	if err != nil || cache == "" {
		return "", fmt.Errorf("browser profile dir: no user cache dir: %v", err)
	}
	base := filepath.Join(cache, "orion")
	if err := ensureBrowserProfileBase1310(base); err != nil {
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
