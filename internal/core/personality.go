package core

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"unicode/utf8"

	"github.com/irfan/orion/internal/filelock"
)

// Personality — Orion's voice.
//
// The personality file is style and voice ONLY. It lives in the user's
// data dir (for example ~/.orion/personality.md) and is loaded once at
// agent startup, so the user can change how Orion sounds without
// rebuilding. It is never allowed to change what Orion may do: the
// operating instructions in systemPrompt (safety, denylist, gate,
// approval behavior) always win on any conflict, and SystemPrompt
// states that ordering in the assembled prompt.

const (
	// personalityFileName is the user-editable voice file, read from
	// the agent's data dir at startup.
	personalityFileName = "personality.md"
	// maxPersonalityBytes caps the file: a personality is a few
	// paragraphs of voice, not a manual. Oversize input is
	// truncated, never rejected.
	maxPersonalityBytes = 8192
)

// defaultPersonality is the built-in voice, used when the user file is
// missing, unreadable, or empty. Short, Bengali-first, human — no
// AI-ish filler.
const defaultPersonality = `বাংলায় কথা বলি — টেকনিক্যাল শব্দ ইংরেজিতে। সংক্ষেপে, কাজের কথায় আসি; ভূমিকা নেই, "আমি AI" জাতীয় কথা নেই।
উত্তর গুছিয়ে দিই: দরকারি কথা আগে, তারপর বিস্তারিত — মানুষের মতো করে, লম্বা লিস্ট নয়।
কাজ শেষে বলি কী হলো আর কী বাকি — তিন লাইনের বেশি নয়।`

// loadPersonality reads the user voice file from dir. A missing or
// unreadable file, or an empty one, falls back to the built-in
// default — never an error. Oversize input is truncated to
// maxPersonalityBytes without splitting a multi-byte rune.
func loadPersonality(dir string) string {
	if dir == "" {
		return defaultPersonality
	}
	// Symlink containment (personality1311): refuse a symlinked
	// or non-directory FINAL component of dir — the file lives
	// directly in the data dir, so a planted link there (or at
	// personality.md itself) would load outside content into the
	// system prompt. Symlinked ancestors are allowed; absent dir
	// keeps the default fallback. Clean first (persclean1313):
	// dir is cfg.DataDir verbatim, and Lstat("link/") or
	// Lstat("link/.") reports the target directory, skipping the
	// refusal — the cleaned spelling makes the checked final
	// component the one OpenRoot uses.
	dir = filepath.Clean(dir)
	fi, err := os.Lstat(dir)
	if err != nil || fi.Mode()&os.ModeSymlink != 0 || !fi.IsDir() {
		return defaultPersonality
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return defaultPersonality
	}
	defer root.Close()
	// Bounded read (statecap18 r266): plain os.ReadFile blocked
	// forever on a FIFO at personality.md and loaded an
	// arbitrarily large file whole before truncating. O_NONBLOCK
	// open, regular file only, read at most cap+1 — truncation
	// semantics preserved. O_NOFOLLOW + OpenRoot (personality1311)
	// refuse a symlinked personality.md and contain the open in
	// the checked dir.
	f, err := filelock.OpenRootFile(root, personalityFileName, os.O_RDONLY|filelock.Nonblock|filelock.NoFollow, 0)
	if err != nil {
		return defaultPersonality
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return defaultPersonality
	}
	b, err := io.ReadAll(io.LimitReader(f, maxPersonalityBytes+1))
	if err != nil || len(bytes.TrimSpace(b)) == 0 {
		return defaultPersonality
	}
	if len(b) > maxPersonalityBytes {
		b = b[:maxPersonalityBytes]
		for len(b) > 0 && !utf8.Valid(b) {
			b = b[:len(b)-1]
		}
	}
	return string(b)
}
