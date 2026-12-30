package sandbox

import (
	"errors"
	"os/exec"
)

// The native preview has no process-isolation backend. Keep every
// confinement request fail-closed, including opt-in Linux fallback modes.
var ErrSeccompUnavailable = errors.New("sandbox: Linux namespaces and seccomp are unavailable on Windows")

func Available() bool                          { return false }
func AvailabilityError() error                 { return ErrSeccompUnavailable }
func BwrapAvailable() bool                     { return false }
func BwrapAvailabilityError() error            { return ErrSeccompUnavailable }
func Ordering() string                         { return "unsupported" }
func (Config) Prepare(*exec.Cmd, string) error { return ErrSeccompUnavailable }
