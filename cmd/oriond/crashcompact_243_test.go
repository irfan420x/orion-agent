package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/irfan/orion/internal/messaging"
	"github.com/irfan/orion/internal/selfheal"
)

// r243 lane C: deploy stops (SIGTERM) every 4-5 min built a
// crash-loop streak because only operator /restart marked
// CleanRestart; the SIGTERM/SIGINT shutdown path never did, and
// MarkHealthy needs 5m sustained healthy polling a deploy
// cadence never reaches. 4th rapid start notified the owner
// (2026-12-17 ~14:12 SGT) though nothing crashed. A clean
// signal shutdown must mark clean restart so the next boot does
// not count; rapid starts WITHOUT the marker still streak
// (pinned in internal/selfheal TestCrashLoop*).
func TestSIGTERMCleanShutdownMarksCleanRestart(t *testing.T) {
	scratchHome(t)
	home := os.Getenv("HOME")
	dataDir := home + "/.orion"
	cfg := `{"default_provider":"ollama","providers":{"ollama":{"name":"ollama","base_url":"http://localhost:11434","model":"llama3.1"}},"telegram_token":"123456:AAAAAAAAAAAAAAAAAAAA","telegram_allowed_chats":[42],"data_dir":"` + dataDir + `"}`
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dataDir+"/config.json", []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	// Seed a prior rapid start 1m ago: this boot is streak 2
	// (no backoff delay), and without a clean marker the next
	// rapid boot would be streak 3.
	statePath := filepath.Join(dataDir, crashStateFileName)
	seed := fmt.Sprintf(`{"streak":1,"last_start_unix":%d}`, time.Now().Add(-time.Minute).Unix())
	if err := os.WriteFile(statePath, []byte(seed), 0o600); err != nil {
		t.Fatal(err)
	}
	srv := fakeBotAPI(t)
	defer srv.Close()
	messaging.SetDefaultBaseURL(srv.URL)
	defer messaging.SetDefaultBaseURL("")

	codeCh, _ := startDaemon(t)
	if err := syscall.Kill(os.Getpid(), syscall.SIGTERM); err != nil {
		t.Fatalf("SIGTERM: %v", err)
	}
	select {
	case code := <-codeCh:
		if code != 0 {
			t.Fatalf("SIGTERM exit code = %d, want 0", code)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("daemon did not exit within 30s of SIGTERM")
	}

	raw, err := os.ReadFile(statePath)
	if err != nil {
		t.Fatal(err)
	}
	var st struct {
		Streak       int  `json:"streak"`
		CleanRestart bool `json:"clean_restart"`
	}
	if err := json.Unmarshal(raw, &st); err != nil {
		t.Fatalf("state file %s: %v", raw, err)
	}
	if !st.CleanRestart {
		t.Errorf("after clean SIGTERM shutdown state = %s, want clean_restart=true", raw)
	}
	// The next rapid boot (deploy start seconds later) must not
	// count toward the streak.
	d, err := selfheal.RecordStart(statePath, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if d.Streak != 1 || d.Notify {
		t.Errorf("boot after clean shutdown: streak=%d notify=%v, want 1/false", d.Streak, d.Notify)
	}
}
