// install_execbit_test.go — r229: pin the executable bit on the
// repo-root shell scripts. install.sh lost mode 100755 in 5e01bd22
// (a one-line echo edit rewrote it as 100644), so the documented
// `./install.sh` failed with Permission denied on a fresh clone.
// The other install tests invoke `bash install.sh`, which needs no
// exec bit, so the suite never caught it. On checkout the on-disk
// mode mirrors the git index mode (core.fileMode), so statting the
// working tree pins the committed 100755.
package orion_test

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestRootShellScriptsExecutable(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no POSIX exec bit on Windows")
	}
	root := installTestRepoRoot(t)
	scripts, err := filepath.Glob(filepath.Join(root, "*.sh"))
	if err != nil {
		t.Fatalf("glob root scripts: %v", err)
	}
	if len(scripts) == 0 {
		t.Fatalf("no root *.sh found under %s; pin would be vacuous", root)
	}
	for _, script := range scripts {
		info, err := os.Stat(script)
		if err != nil {
			t.Errorf("stat %s: %v", filepath.Base(script), err)
			continue
		}
		if info.Mode().Perm()&0o111 == 0 {
			t.Errorf("%s mode %v has no executable bit; documented ./%s would fail with Permission denied (git index must be 100755)",
				filepath.Base(script), info.Mode().Perm(), filepath.Base(script))
		}
	}
}
