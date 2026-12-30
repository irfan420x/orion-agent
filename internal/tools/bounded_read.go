package tools

// Bounded regular-file reads (statecap19 r267): plain
// os.ReadFile/os.Open block forever opening a FIFO and load
// unbounded bytes; a prior Lstat/Stat size check does not bind
// the opened object (symlink target, FIFO swap race). These
// helpers open O_NONBLOCK, refuse non-regular files, and read
// at most cap+1 bytes so over-cap is refused, never truncated
// or repaired. Symlink-to-regular is followed, preserving the
// prior os.ReadFile semantics at the call sites that use them;
// callers map the error into their existing missing/corrupt leg.

import (
	"fmt"
	"io"
	"os"

	"github.com/irfan/orion/internal/filelock"
)

// openRegularFile opens path read-only without blocking and
// refuses anything that is not a regular file.
func openRegularFile(path string) (*os.File, error) {
	f, err := filelock.OpenFile(path, os.O_RDONLY|filelock.Nonblock, 0)
	if err != nil {
		return nil, err
	}
	info, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, err
	}
	if !info.Mode().IsRegular() {
		_ = f.Close()
		return nil, fmt.Errorf("tools: %q is not a regular file; refusing to read", path)
	}
	return f, nil
}

// readRegularFileBounded reads path whole, refusing non-regular
// files and anything over cap bytes.
func readRegularFileBounded(path string, cap int64) ([]byte, error) {
	f, err := openRegularFile(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, cap+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > cap {
		return nil, fmt.Errorf("tools: %q is over the %d-byte cap; refusing to read", path, cap)
	}
	return data, nil
}

// chmodRegularNoFollow chmods a regular file via a NOFOLLOW
// non-blocking fd (statecap28 r277); a symlink/FIFO plant is
// refused, never followed.
func chmodRegularNoFollow(path string, perm os.FileMode) error {
	f, err := filelock.OpenFile(path, os.O_RDONLY|filelock.NoFollow|filelock.Nonblock, 0)
	if err != nil {
		return err
	}
	defer f.Close()
	if info, err := f.Stat(); err != nil {
		return err
	} else if !info.Mode().IsRegular() {
		return fmt.Errorf("tools: %q is not a regular file; refusing to chmod", path)
	}
	return f.Chmod(perm)
}

// chmodPlainDirNoFollow chmods a plain directory via a
// NOFOLLOW non-blocking fd (statecap28 r277).
func chmodPlainDirNoFollow(dir string, perm os.FileMode) error {
	d, err := filelock.OpenFile(dir, os.O_RDONLY|filelock.NoFollow|filelock.Nonblock, 0)
	if err != nil {
		return err
	}
	defer d.Close()
	if info, err := d.Stat(); err != nil {
		return err
	} else if !info.IsDir() {
		return fmt.Errorf("tools: %q is not a directory; refusing to chmod", dir)
	}
	return d.Chmod(perm)
}
