package tools

// planclear1337: pin the clearStoredPlan Remove leg against
// planted symlinks. Root-cause read at main 2e74b599 found no
// static escape: clearStoredPlan takes lockState first, and
// lockState calls ensurePlanningDir (checkPlanningDir refuses a
// symlinked chats/, bucket dir, or local/ below the data dir,
// plus resolved containment) before os.Remove runs; a symlinked
// plans.json itself is unlinked as a link, its target untouched
// (the exit_plan_mode repair path depends on that). No test
// pinned any of this, so a future refactor dropping the
// lockState/ensure ordering would silently reopen an outside
// delete. These pins fail if that ordering regresses.
// Residual (unchanged, stated): a swap between
// ensurePlanningDir and os.Remove is the same post-check race
// as every planning leg; there is no OpenRoot fd anchoring in
// the planning store.

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func planClear1337Plan() *planState {
	return &planState{
		ID:        "plan_1337",
		Goal:      "pin clear leg",
		Requester: 111,
		CreatedAt: time.Now().UTC().Format(time.RFC3339),
		ExpiresAt: time.Now().UTC().Add(time.Hour).Format(time.RFC3339),
	}
}

// Planted directory symlinks below the data dir (chats/, the
// bucket dir itself, local/): clear must refuse and the outside
// plans.json must survive.
func TestPlanClear1337PlantedDirSymlinksRefused(t *testing.T) {
	cases := []struct {
		name  string
		plant func(t *testing.T, dataDir, outside string) (dir string)
	}{
		{
			name: "chats symlink",
			plant: func(t *testing.T, dataDir, outside string) string {
				if err := os.MkdirAll(filepath.Join(outside, "111"), 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(outside, "111", planningPlansFile), []byte("{}\n"), 0o600); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(outside, filepath.Join(dataDir, "chats")); err != nil {
					t.Fatal(err)
				}
				return filepath.Join(dataDir, "chats", "111")
			},
		},
		{
			name: "bucket symlink",
			plant: func(t *testing.T, dataDir, outside string) string {
				if err := os.WriteFile(filepath.Join(outside, planningPlansFile), []byte("{}\n"), 0o600); err != nil {
					t.Fatal(err)
				}
				if err := os.MkdirAll(filepath.Join(dataDir, "chats"), 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(outside, filepath.Join(dataDir, "chats", "111")); err != nil {
					t.Fatal(err)
				}
				return filepath.Join(dataDir, "chats", "111")
			},
		},
		{
			name: "local symlink",
			plant: func(t *testing.T, dataDir, outside string) string {
				if err := os.WriteFile(filepath.Join(outside, planningPlansFile), []byte("{}\n"), 0o600); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(outside, filepath.Join(dataDir, "local")); err != nil {
					t.Fatal(err)
				}
				return filepath.Join(dataDir, "local")
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dataDir := t.TempDir()
			outside := t.TempDir()
			dir := tc.plant(t, dataDir, outside)
			store := NewPlanningStore(dataDir)
			store.mu.Lock()
			defer store.mu.Unlock()
			if err := clearStoredPlan(store, context.Background(), dir, ""); err == nil {
				t.Fatal("clearStoredPlan through planted dir symlink must refuse")
			}
			// The ID-scoped leg must refuse too (load leg first).
			if err := clearStoredPlanIf(store, context.Background(), dir, "", "plan_1337"); err == nil {
				t.Fatal("clearStoredPlanIf through planted dir symlink must refuse")
			}
			found := false
			_ = filepath.Walk(outside, func(path string, info os.FileInfo, err error) error {
				if err == nil && !info.IsDir() && filepath.Base(path) == planningPlansFile {
					found = true
				}
				return nil
			})
			if !found {
				t.Fatal("outside plans.json was deleted through planted dir symlink")
			}
		})
	}
}

// A symlinked plans.json in a real bucket: clear removes the
// link only, the outside target survives. This is the
// exit_plan_mode repair path for a refused-symlink plan file.
func TestPlanClear1337PlanFileSymlinkRemovesLinkOnly(t *testing.T) {
	dataDir := t.TempDir()
	outside := t.TempDir()
	target := filepath.Join(outside, "victim.json")
	if err := os.WriteFile(target, []byte("keep me\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(dataDir, "chats", "111")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, planningPlansFile)
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	store := NewPlanningStore(dataDir)
	store.mu.Lock()
	defer store.mu.Unlock()
	if err := clearStoredPlan(store, context.Background(), dir, ""); err != nil {
		t.Fatalf("clearStoredPlan with symlinked plans.json: %v", err)
	}
	if _, err := os.Lstat(link); !os.IsNotExist(err) {
		t.Fatalf("plan link still present (lstat err = %v)", err)
	}
	data, err := os.ReadFile(target)
	if err != nil || string(data) != "keep me\n" {
		t.Fatalf("outside target = %q, %v; want untouched", data, err)
	}
}

// Preserved: a real stored plan clears, clearing an absent plan
// is a no-op, and a symlinked ancestor at/above the data dir
// still clears (consistent with the read/write legs).
func TestPlanClear1337RealAbsentAndAncestorPreserved(t *testing.T) {
	dataDir := t.TempDir()
	store := NewPlanningStore(dataDir)
	dir := filepath.Join(dataDir, "chats", "111")
	store.mu.Lock()
	if err := clearStoredPlan(store, context.Background(), dir, ""); err != nil {
		store.mu.Unlock()
		t.Fatalf("clearStoredPlan absent: %v", err)
	}
	if err := saveStoredPlan(store, context.Background(), dir, "", planClear1337Plan()); err != nil {
		store.mu.Unlock()
		t.Fatalf("saveStoredPlan: %v", err)
	}
	if err := clearStoredPlan(store, context.Background(), dir, ""); err != nil {
		store.mu.Unlock()
		t.Fatalf("clearStoredPlan real: %v", err)
	}
	plan, expired, err := loadStoredPlan(store, dir, "")
	store.mu.Unlock()
	if err != nil || plan != nil || expired {
		t.Fatalf("loadStoredPlan after clear = %+v, %v, %v; want nil, false, nil", plan, expired, err)
	}

	real := t.TempDir()
	link := filepath.Join(t.TempDir(), "data-link")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	store2 := NewPlanningStore(link)
	dir2 := filepath.Join(link, "chats", "111")
	store2.mu.Lock()
	defer store2.mu.Unlock()
	if err := saveStoredPlan(store2, context.Background(), dir2, "", planClear1337Plan()); err != nil {
		t.Fatalf("saveStoredPlan under symlinked dataDir: %v", err)
	}
	if err := clearStoredPlan(store2, context.Background(), dir2, ""); err != nil {
		t.Fatalf("clearStoredPlan under symlinked dataDir: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(real, "chats", "111", planningPlansFile)); !os.IsNotExist(err) {
		t.Fatalf("plan file under resolved dataDir still present (lstat err = %v)", err)
	}
}
