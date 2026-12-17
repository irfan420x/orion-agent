package roles

// statecap35 r284: per-role 1MiB cap left the roles
// directory aggregate unbounded — LoadDir parsed every
// *.md into one map. Count+total caps, refuse-not-repair.

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestStatecap35RolesOverCountRefused(t *testing.T) {
	dataDir := t.TempDir()
	dir := RolesDirFor(dataDir)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 1025; i++ {
		name := fmt.Sprintf("role%04d", i)
		content := "---\nname: " + name + "\ntools: [file_read]\n---\nprompt\n"
		if err := os.WriteFile(filepath.Join(dir, name+".md"), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := LoadDir(dataDir, testTools); err == nil {
		t.Fatal("over-count roles loaded without error")
	} else if !strings.Contains(err.Error(), "cap") {
		t.Fatalf("over-count refusal should name the cap, got: %v", err)
	}
}

func TestStatecap35RolesInnocentPreserved(t *testing.T) {
	dataDir := t.TempDir()
	writeRole(t, dataDir, "alpha", "---\nname: alpha\ntools: [file_read]\n---\nalpha prompt\n")
	writeRole(t, dataDir, "beta", "---\nname: beta\ntools: [grep]\n---\nbeta prompt\n")
	all, err := LoadDir(dataDir, testTools)
	if err != nil || len(all) != 2 || all["alpha"].Prompt != "alpha prompt" || all["beta"].Prompt != "beta prompt" {
		t.Fatalf("innocent LoadDir = %+v, %v", all, err)
	}
}
