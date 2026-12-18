package tools

import (
	"os"
	"path/filepath"
	"testing"
)

// r565: real Chrome channel is preferred over chromium; the
// fallback order after Chrome stays chromium-family.
func TestBrowserCandidatesChromeFirst565(t *testing.T) {
	want := []string{
		"google-chrome", "google-chrome-stable",
		"chromium", "chromium-browser",
		"brave", "brave-browser",
		"microsoft-edge", "microsoft-edge-stable",
	}
	if len(browserBinaryCandidates) != len(want) {
		t.Fatalf("candidates = %v, want %v", browserBinaryCandidates, want)
	}
	for i := range want {
		if browserBinaryCandidates[i] != want[i] {
			t.Fatalf("candidates = %v, want %v", browserBinaryCandidates, want)
		}
	}
}

// r565: channel classification is honest — only google-chrome*
// is "chrome"; chromium/brave/edge are never labelled Chrome.
func TestBrowserChannel565(t *testing.T) {
	cases := map[string]string{
		"/usr/bin/google-chrome":        "chrome",
		"google-chrome-stable":          "chrome",
		"/snap/bin/chromium":            "chromium",
		"chromium-browser":              "chromium",
		"/usr/bin/brave-browser":        "brave",
		"microsoft-edge-stable":         "edge",
		"/opt/custom/my-browser":        "other",
		"":                              "other",
		"/usr/bin/google-chrome-helper": "other",
	}
	for in, want := range cases {
		if got := browserChannel565(in); got != want {
			t.Errorf("browserChannel565(%q) = %q, want %q", in, got, want)
		}
	}
}

// r565: the profile is persistent — same dir across calls,
// contents survive, 0700, and a stale DevToolsActivePort from
// the previous run is cleared before launch.
func TestPersistentBrowserProfile565(t *testing.T) {
	cache := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", cache)

	dir1, err := persistentBrowserProfileDir565()
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(cache, "orion", "chrome-profile")
	if dir1 != want {
		t.Fatalf("profile = %q, want %q", dir1, want)
	}
	if info, err := os.Stat(dir1); err != nil || info.Mode().Perm() != 0o700 {
		t.Fatalf("profile stat = %v, %v; want 0700 dir", info, err)
	}
	marker := filepath.Join(dir1, "Cookies")
	if err := os.WriteFile(marker, []byte("kept"), 0o600); err != nil {
		t.Fatal(err)
	}
	stale := filepath.Join(dir1, "DevToolsActivePort")
	if err := os.WriteFile(stale, []byte("9999\n/devtools/browser/stale"), 0o600); err != nil {
		t.Fatal(err)
	}

	dir2, err := persistentBrowserProfileDir565()
	if err != nil {
		t.Fatal(err)
	}
	if dir2 != dir1 {
		t.Fatalf("second call = %q, want same %q", dir2, dir1)
	}
	if _, err := os.Stat(marker); err != nil {
		t.Fatalf("profile contents not persistent: %v", err)
	}
	if _, err := os.Stat(stale); !os.IsNotExist(err) {
		t.Fatalf("stale DevToolsActivePort not cleared: %v", err)
	}
}

// r565: a symlinked or non-directory profile path is refused
// fail-closed, never followed into another location.
func TestPersistentBrowserProfileRefusesSymlink565(t *testing.T) {
	cache := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", cache)
	base := filepath.Join(cache, "orion")
	if err := os.MkdirAll(base, 0o700); err != nil {
		t.Fatal(err)
	}
	elsewhere := t.TempDir()
	if err := os.Symlink(elsewhere, filepath.Join(base, "chrome-profile")); err != nil {
		t.Fatal(err)
	}
	if _, err := persistentBrowserProfileDir565(); err == nil {
		t.Fatal("symlinked profile dir accepted, want refusal")
	}
}
