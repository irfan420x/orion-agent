package tools

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// shotdir1335: the capture write legs must not follow a planted
// symlink at ~/.orion/screenshots and land screen pixels outside
// the intended dir. shotprune1331 guarded only the prune sweep.

func shotPNG1335(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 4, 4))
	img.Set(0, 0, color.RGBA{255, 0, 0, 255})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// shotTool1335 returns a screenshot tool whose home is home and
// whose fake spectacle writes a PNG to the -o path, recording
// every capture path it was asked to write.
func shotTool1335(t *testing.T, home string, wrote *[]string) *screenshotTool {
	t.Helper()
	t.Setenv("DISPLAY", ":1")
	t.Setenv("WAYLAND_DISPLAY", "")
	tool := newScreenshotTool()
	tool.homeDir = func() (string, error) { return home, nil }
	tool.lookPath = func(name string) (string, error) { return "/usr/bin/" + name, nil }
	tool.execCmd = func(ctx context.Context, name string, args ...string) (string, error) {
		for i, a := range args {
			if a == "-o" && i+1 < len(args) {
				*wrote = append(*wrote, args[i+1])
				if err := os.WriteFile(args[i+1], shotPNG1335(t), 0600); err != nil {
					return "", err
				}
			}
		}
		return "", nil
	}
	return tool
}

func TestCaptureScreenSymlinkedScreenshotsDirRefused1335(t *testing.T) {
	base := t.TempDir()
	home := filepath.Join(base, "home")
	outside := filepath.Join(base, "outside")
	if err := os.MkdirAll(filepath.Join(home, ".orion"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(outside, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(home, ".orion", "screenshots")); err != nil {
		t.Fatal(err)
	}
	var wrote []string
	tool := shotTool1335(t, home, &wrote)
	_, err := tool.captureScreen(context.Background())
	if err == nil {
		t.Fatalf("captureScreen through symlinked screenshots dir = nil error, backend wrote %v", wrote)
	}
	if !strings.Contains(err.Error(), "symlink") {
		t.Errorf("captureScreen error = %v, want symlink refusal", err)
	}
	if len(wrote) != 0 {
		t.Errorf("backend invoked with %v, want no capture write through the link", wrote)
	}
	entries, rerr := os.ReadDir(outside)
	if rerr != nil {
		t.Fatal(rerr)
	}
	if len(entries) != 0 {
		t.Errorf("outside dir has %d entries, want empty", len(entries))
	}
}

func TestCaptureScreenAbsentAndRealScreenshotsDir1335(t *testing.T) {
	for _, precreate := range []bool{false, true} {
		home := filepath.Join(t.TempDir(), "home")
		if precreate {
			if err := os.MkdirAll(filepath.Join(home, ".orion", "screenshots"), 0700); err != nil {
				t.Fatal(err)
			}
		}
		var wrote []string
		tool := shotTool1335(t, home, &wrote)
		img, err := tool.captureScreen(context.Background())
		if err != nil {
			t.Fatalf("precreate=%v captureScreen: %v", precreate, err)
		}
		if img == nil || len(wrote) != 1 {
			t.Fatalf("precreate=%v img=%v wrote=%v, want one capture", precreate, img, wrote)
		}
		dir := filepath.Join(home, ".orion", "screenshots")
		if filepath.Dir(wrote[0]) != dir {
			t.Errorf("precreate=%v wrote %q, want under %q", precreate, wrote[0], dir)
		}
		info, err := os.Lstat(dir)
		if err != nil || !info.IsDir() || info.Mode().Perm() != 0700 {
			t.Errorf("precreate=%v screenshots dir info=%v err=%v, want real 0700 dir", precreate, info, err)
		}
	}
}

func TestCaptureScreenSymlinkedOrionAncestorAllowed1335(t *testing.T) {
	base := t.TempDir()
	realHome := filepath.Join(base, "realhome")
	if err := os.MkdirAll(filepath.Join(realHome, ".orion", "screenshots"), 0700); err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(base, "home")
	if err := os.MkdirAll(home, 0700); err != nil {
		t.Fatal(err)
	}
	// ~/.orion itself is a symlink (relocated data dir): only the
	// final screenshots component is refused, ancestors allowed.
	if err := os.Symlink(filepath.Join(realHome, ".orion"), filepath.Join(home, ".orion")); err != nil {
		t.Fatal(err)
	}
	var wrote []string
	tool := shotTool1335(t, home, &wrote)
	if _, err := tool.captureScreen(context.Background()); err != nil {
		t.Fatalf("captureScreen with symlinked .orion ancestor: %v", err)
	}
	if len(wrote) != 1 {
		t.Errorf("wrote %v, want one capture", wrote)
	}
}

func TestEnsureScreenshotDirNonDirectoryRefused1335(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "screenshots")
	if err := os.WriteFile(dir, []byte("x"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := ensureScreenshotDir(dir); err == nil {
		t.Errorf("ensureScreenshotDir on regular file = nil error, want refusal")
	}
	link := filepath.Join(t.TempDir(), "screenshots")
	if err := os.Symlink(t.TempDir(), link); err != nil {
		t.Fatal(err)
	}
	// Trailing-slash spelling must not make Lstat follow the link.
	if err := ensureScreenshotDir(link + "/"); err == nil {
		t.Errorf("ensureScreenshotDir on symlinked dir (slash spelling) = nil error, want refusal")
	}
}
