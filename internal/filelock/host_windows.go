package filelock

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"unsafe"
)

// These are Orion flags, never passed through to Go's Windows OpenFile.
const (
	Nonblock = 1 << 28
	NoFollow = 1 << 29
)

func regularHandle(f *os.File) (syscall.ByHandleFileInformation, error) {
	var info syscall.ByHandleFileInformation
	defer runtime.KeepAlive(f)
	h := syscall.Handle(f.Fd())
	typ, err := syscall.GetFileType(h)
	if err != nil {
		return info, err
	}
	if typ != syscall.FILE_TYPE_DISK {
		return info, fs.ErrInvalid
	}
	if err = syscall.GetFileInformationByHandle(h, &info); err != nil {
		return info, err
	}
	if info.FileAttributes&syscall.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		return info, syscall.ELOOP
	}
	return info, nil
}

// OpenFile never truncates before checking identity. The preview only
// supports local disk paths. Reject UNC/device paths and alternate streams.
func OpenFile(path string, flags int, _ os.FileMode) (*os.File, error) {
	fail := func(err error) (*os.File, error) { return nil, &os.PathError{Op: "open", Path: path, Err: err} }
	full, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	if len(filepath.VolumeName(full)) != 2 || strings.Contains(full[2:], ":") ||
		flags & ^(os.O_WRONLY|os.O_RDWR|os.O_CREATE|os.O_EXCL|os.O_APPEND|Nonblock|NoFollow) != 0 {
		return fail(fs.ErrInvalid)
	}
	name, err := syscall.UTF16PtrFromString(full)
	if err != nil {
		return fail(err)
	}
	access := uint32(syscall.GENERIC_READ)
	if flags&os.O_RDWR != 0 {
		access |= syscall.GENERIC_WRITE
	}
	if flags&os.O_WRONLY != 0 {
		access = syscall.GENERIC_WRITE
	}
	if flags&os.O_APPEND != 0 {
		access = access&^syscall.GENERIC_WRITE | syscall.FILE_APPEND_DATA
	}
	create := uint32(syscall.OPEN_EXISTING)
	if flags&os.O_CREATE != 0 {
		create = syscall.OPEN_ALWAYS
		if flags&os.O_EXCL != 0 {
			create = syscall.CREATE_NEW
		}
	}
	attr := uint32(syscall.FILE_FLAG_BACKUP_SEMANTICS)
	if flags&NoFollow != 0 {
		attr |= syscall.FILE_FLAG_OPEN_REPARSE_POINT
	}
	h, err := syscall.CreateFile(name, access, syscall.FILE_SHARE_READ|syscall.FILE_SHARE_WRITE|syscall.FILE_SHARE_DELETE, nil, create, attr, 0)
	if err != nil {
		return fail(err)
	}
	f := os.NewFile(uintptr(h), full)
	info, err := regularHandle(f)
	if err == nil && flags&(os.O_RDWR|os.O_WRONLY) != 0 && info.NumberOfLinks != 1 {
		err = fs.ErrPermission
	}
	if err != nil {
		f.Close()
		return fail(err)
	}
	return f, nil
}

// The root must remain pinned. Reject destructive opens and compare
// identities before exposing an existing handle to the caller.
func OpenRootFile(root *os.Root, path string, flags int, mode os.FileMode) (*os.File, error) {
	if flags&os.O_TRUNC != 0 || (flags&os.O_CREATE != 0 && flags&os.O_EXCL == 0) {
		return nil, fs.ErrInvalid
	}
	var before fs.FileInfo
	if flags&os.O_CREATE == 0 {
		var err error
		before, err = root.Lstat(path)
		if err != nil {
			return nil, err
		}
		if !before.Mode().IsRegular() {
			return nil, syscall.ELOOP
		}
	}
	f, err := root.OpenFile(path, flags&^(Nonblock|NoFollow), mode)
	if err != nil {
		return nil, err
	}
	info, err := regularHandle(f)
	if err == nil && info.NumberOfLinks != 1 {
		err = fs.ErrPermission
	}
	if err == nil && before != nil {
		var after fs.FileInfo
		after, err = f.Stat()
		if err == nil && !os.SameFile(before, after) {
			err = fs.ErrPermission
		}
	}
	if err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

var lockFileEx = syscall.NewLazyDLL("kernel32.dll").NewProc("LockFileEx")

// LockHandle uses the same one-byte exclusive region for every cooperating
// opener. Close releases it. Preserve the retry contract on contention.
func LockHandle(f *os.File, wait bool) error {
	const exclusive = 2
	const failImmediately = 1
	const lockViolation = syscall.Errno(33)
	flags := uintptr(exclusive)
	if !wait {
		flags |= failImmediately
	}
	var offset syscall.Overlapped
	ok, _, err := lockFileEx.Call(f.Fd(), flags, 0, 1, 0, uintptr(unsafe.Pointer(&offset)))
	runtime.KeepAlive(f)
	if ok != 0 {
		return nil
	}
	if !wait && errors.Is(err, lockViolation) {
		return syscall.EWOULDBLOCK
	}
	return err
}

func LinkCount(f *os.File, _ os.FileInfo) (uint64, error) {
	info, err := regularHandle(f)
	return uint64(info.NumberOfLinks), err
}

func FileID(path string, expected os.FileInfo) (uint64, uint64, error) {
	f, err := OpenFile(path, os.O_RDONLY|NoFollow, 0)
	if err != nil {
		return 0, 0, err
	}
	defer f.Close()
	actual, err := f.Stat()
	if err != nil {
		return 0, 0, err
	}
	if !os.SameFile(actual, expected) {
		return 0, 0, fs.ErrPermission
	}
	info, err := regularHandle(f)
	return uint64(info.VolumeSerialNumber), uint64(info.FileIndexHigh)<<32 | uint64(info.FileIndexLow), err
}
