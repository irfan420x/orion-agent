package launchargs

import (
	"errors"
	"io/fs"
	"os/exec"
	"syscall"
)

// A Linux process-group lifecycle cannot be emulated by starting a bare
// child. Cmd.Start checks Err before execution, even on hook paths.
var errProcess = errors.New("orion: external process execution unavailable on Windows")

func Group(cmd *exec.Cmd)              { cmd.Err = errProcess }
func Session(cmd *exec.Cmd)            { cmd.Err = errProcess }
func Signal(int, syscall.Signal) error { return errProcess }
func Access(string, uint32) error      { return fs.ErrPermission }
