//go:build !windows

package launchargs

import (
	"os/exec"
	"syscall"
)

func Group(cmd *exec.Cmd)                      { cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true} }
func Session(cmd *exec.Cmd)                    { cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true} }
func Signal(pid int, sig syscall.Signal) error { return syscall.Kill(pid, sig) }
func Access(path string, mode uint32) error    { return syscall.Access(path, mode) }
