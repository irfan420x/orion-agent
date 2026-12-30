//go:build !windows

package filelock

import (
	"os"
	"syscall"
)

const (
	Nonblock = syscall.O_NONBLOCK
	NoFollow = syscall.O_NOFOLLOW
)

func OpenFile(path string, flags int, mode os.FileMode) (*os.File, error) {
	return os.OpenFile(path, flags, mode)
}

func OpenRootFile(root *os.Root, path string, flags int, mode os.FileMode) (*os.File, error) {
	return root.OpenFile(path, flags, mode)
}

// LockHandle holds an exclusive lock until the file is closed.
func LockHandle(f *os.File, wait bool) error {
	op := syscall.LOCK_EX
	if !wait {
		op |= syscall.LOCK_NB
	}
	return syscall.Flock(int(f.Fd()), op)
}

func LinkCount(f *os.File, info os.FileInfo) (uint64, error) {
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, os.ErrInvalid
	}
	return uint64(st.Nlink), nil
}

func FileID(_ string, info os.FileInfo) (uint64, uint64, error) {
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, 0, os.ErrInvalid
	}
	return uint64(st.Dev), uint64(st.Ino), nil
}
