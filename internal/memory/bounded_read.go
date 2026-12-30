package memory

import (
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/irfan/orion/internal/filelock"
)

// Bounded state-file reads (statecap16 r264): plain os.ReadFile
// blocked forever on a FIFO at the state path and loaded an
// arbitrarily large file into memory. O_NONBLOCK open, regular
// file only, cap+1 read, refuse over-cap (never truncate, never
// repair). Symlink-to-regular preserved (follow variant,
// statecap3/6/7 policy; local helper until internal/statefile
// promotes).
const (
	// maxMemoryFileBytes caps memory.json. The writer retains at
	// most MaxMessages messages; facts are uncapped in count and
	// size, so the cap is generous (backup-manifest precedent)
	// while still bounded.
	maxMemoryFileBytes = 16 << 20
	// maxSessionMemoryReadBytes caps session-memory.md reads. The
	// writer caps the file at MaxSessionMemoryBytes (64 KiB) and
	// Append trims oversize existing content back to that cap;
	// 1 MiB preserves that trim-repair behaviour for hand-grown
	// files while refusing unbounded loads.
	maxSessionMemoryReadBytes = 1 << 20
	// maxTypedMemoryBytes caps one memories/*.md file. Body size
	// is uncapped in Validate, so the cap is generous (room-meta
	// precedent) while still bounded.
	maxTypedMemoryBytes = 1 << 20
)

// errStateFileOverCap marks a bounded-read refusal for size
// alone, so FileStore open can attempt oversize recovery (F09)
// while every other caller keeps the plain refusal.
var errStateFileOverCap = errors.New("state file over byte cap")

func readMemoryFileBounded(path string, capBytes int64) ([]byte, error) {
	f, err := filelock.OpenFile(path, os.O_RDONLY|filelock.Nonblock, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("state file %q is not a regular file; refusing to load", path)
	}
	data, err := io.ReadAll(io.LimitReader(f, capBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > capBytes {
		return nil, fmt.Errorf("state file %q over %d byte cap; refusing to load: %w", path, capBytes, errStateFileOverCap)
	}
	return data, nil
}
