package tools

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// setuppath1236: the self-setup capability probe must resolve
// ydotool / capture-backend binaries against the ~/.local/bin-
// augmented child PATH (path1216 shape), not the daemon PATH
// exec.LookPath uses. Under a daemon started outside a login
// shell (no ~/.local/bin on PATH) a user-installed ydotool only
// in ~/.local/bin probed as "not installed" and the proposal
// told the owner to apt-install what is already there, while
// the input/screenshot exec legs find the same bare name.
func TestSelfSetupProbeLocalBinPath1236(t *testing.T) {
	home := t.TempDir()
	binDir := filepath.Join(home, ".local", "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	fake := filepath.Join(binDir, "ydotool")
	if err := os.WriteFile(fake, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("PATH", "/usr/bin:/bin") // daemon PATH: no ~/.local/bin

	p := defaultCapabilityProbes()
	got, err := p.lookPath("ydotool")
	if err != nil || got != fake {
		t.Errorf("probe lookPath ydotool = %q, %v; want %q", got, err, fake)
	}
	// Slash names keep exec.LookPath semantics, unchanged.
	if got, err := p.lookPath("/bin/sh"); err != nil || got != "/bin/sh" {
		t.Errorf("probe lookPath /bin/sh = %q, %v; want /bin/sh", got, err)
	}
	if _, err := p.lookPath("orion-no-such-binary1236"); err == nil {
		t.Error("probe lookPath missing binary: want error, got nil")
	}
	// The ydotool capability verdict must not claim "not
	// installed" for the user-installed binary; socket state is
	// the only remaining question.
	st := probeYdotoolSocket(p)
	if strings.Contains(st.Detail, "not installed") {
		t.Errorf("probeYdotoolSocket detail = %q; user ydotool must count as installed", st.Detail)
	}
}
