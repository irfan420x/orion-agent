package launchargs

import (
	"errors"
	"os"
	"os/exec"
	"testing"
)

func TestWindowsRejectUnsupportedProcess(t *testing.T) {
	for _, configure := range []func(*exec.Cmd){Group, Session} {
		cmd := exec.Command(os.Args[0], "-test.run=^$")
		configure(cmd)
		if err := cmd.Run(); !errors.Is(err, errProcess) || cmd.Process != nil {
			t.Fatalf("unsupported process started: %v", err)
		}
	}
}
