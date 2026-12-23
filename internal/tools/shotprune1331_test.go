package tools

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// shotprune1331: pruneOld must not follow a symlinked
// screenshots dir and delete old files outside it.

func pruneTool1331(now time.Time) *screenshotTool {
	return &screenshotTool{now: func() time.Time { return now }}
}

func writeAged1331(t *testing.T, path string, mtime time.Time) {
	t.Helper()
	if err := os.WriteFile(path, []byte("x"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, mtime, mtime); err != nil {
		t.Fatal(err)
	}
}

func mustExist1331(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Lstat(path); err != nil {
		t.Errorf("%s should survive prune: %v", path, err)
	}
}

func mustGone1331(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		t.Errorf("%s should have been pruned, lstat err = %v", path, err)
	}
}

func TestPruneOldSymlinkedDirRefused1331(t *testing.T) {
	now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	base := t.TempDir()
	outside := filepath.Join(base, "outside")
	if err := os.MkdirAll(outside, 0700); err != nil {
		t.Fatal(err)
	}
	victims := []string{
		filepath.Join(outside, "capture-old.png"),
		filepath.Join(outside, "screenshot-old.png"),
		filepath.Join(outside, "notes-old.txt"),
	}
	writeAged1331(t, victims[0], now.Add(-2*time.Hour))  // past raw retention
	writeAged1331(t, victims[1], now.Add(-25*time.Hour)) // past 24h retention
	writeAged1331(t, victims[2], now.Add(-25*time.Hour))
	link := filepath.Join(base, "screenshots")
	if err := os.Symlink(outside, link); err != nil {
		t.Fatal(err)
	}
	tool := pruneTool1331(now)
	// Plain, trailing-slash and dot spellings must all refuse:
	// Clean before Lstat, so no spelling makes Lstat follow.
	tool.pruneOld(link)
	tool.pruneOld(link + "/")
	tool.pruneOld(filepath.Join(link, "."))
	for _, v := range victims {
		mustExist1331(t, v)
	}
}

func TestPruneOldRealDirStillPrunes1331(t *testing.T) {
	now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	dir := filepath.Join(t.TempDir(), "screenshots")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	oldCapture := filepath.Join(dir, "capture-old.png")
	oldShot := filepath.Join(dir, "screenshot-old.png")
	freshCapture := filepath.Join(dir, "capture-fresh.png")
	freshShot := filepath.Join(dir, "screenshot-fresh.png")
	writeAged1331(t, oldCapture, now.Add(-2*time.Hour))
	writeAged1331(t, oldShot, now.Add(-25*time.Hour))
	writeAged1331(t, freshCapture, now.Add(-time.Minute))
	writeAged1331(t, freshShot, now.Add(-time.Hour))
	pruneTool1331(now).pruneOld(dir)
	mustGone1331(t, oldCapture)
	mustGone1331(t, oldShot)
	mustExist1331(t, freshCapture)
	mustExist1331(t, freshShot)
}

func TestPruneOldSymlinkedAncestorAllowed1331(t *testing.T) {
	now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	base := t.TempDir()
	realShots := filepath.Join(base, "real", "screenshots")
	if err := os.MkdirAll(realShots, 0700); err != nil {
		t.Fatal(err)
	}
	old := filepath.Join(realShots, "screenshot-old.png")
	writeAged1331(t, old, now.Add(-25*time.Hour))
	ancestor := filepath.Join(base, "linkhome")
	if err := os.Symlink(filepath.Join(base, "real"), ancestor); err != nil {
		t.Fatal(err)
	}
	pruneTool1331(now).pruneOld(filepath.Join(ancestor, "screenshots"))
	mustGone1331(t, old)
}
