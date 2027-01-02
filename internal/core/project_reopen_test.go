package core

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Real file_write, file_list, file_read, Agent.Run, FileStore and provider HTTP.
// The only network peer is the in-process httptest server. No shell tool is requested.
func TestProjectReopenAfterBudgetStop(t *testing.T) {
	for _, limit := range []int{0, 65536} {
		t.Run(fmt.Sprintf("limit-%d", limit), func(t *testing.T) {
			state, site := t.TempDir(), t.TempDir()
			files := []string{"index.html", "projects.html", "about.html", "contact.html", "style.css", "main.js"}
			expected := make([]string, len(files))
			for i, s := range files {
				expected[i] = fmt.Sprintf("<!doctype html><title>%s</title>\n", s) + strings.Repeat("<section>work sample number 42</section>\n", 88)
			}
			expected[4] = "body { margin: 0; }\n" + strings.Repeat("/* normal style fixture rule for page */\n", 88)
			expected[5] = "// verified script header\n" + strings.Repeat("// normal script fixture line for page\n", 88)
			prompts := []int{3000, 3500, 4300, 5000, 5800, 6400, 7400, 8350, 9652}
			completions := []int{100, 1400, 1400, 1400, 1400, 1400, 1400, 400, 500}
			mock := newMockOpenAIServer(t, func(call int, req mockRequest) (int, string) {
				if call > 9 {
					return 200, textReply(t, "fixture end")
				}
				name := "file_list"
				args := map[string]any{"path": site}
				if call >= 2 && call <= 7 {
					i := call - 2
					name = "file_write"
					args = map[string]any{"path": filepath.Join(site, files[i]), "content": expected[i]}
				} else if call >= 8 {
					name = "file_read"
					args = map[string]any{"path": filepath.Join(site, files[call-4]), "start_line": 1, "end_line": 1}
				}
				b, _ := json.Marshal(args)
				var r mockChatResponse
				if err := json.Unmarshal([]byte(toolCallReply(t, fmt.Sprintf("file-%d", call), name, string(b), "tool_calls")), &r); err != nil {
					t.Error(err)
				}
				p, c := prompts[call-1], completions[call-1]
				r.Usage.PromptTokens = p
				r.Usage.CompletionTokens = c
				r.Usage.TotalTokens = p + c
				wire, _ := json.Marshal(r)
				return 200, string(wire)
			})
			a, mem := e2eAgent(t, mock.URL(), state)
			a.cfg.MaxSteps = 40
			a.cfg.PerTurnTokenCeiling = limit
			a.RestoreRevealedTools([]string{"file_write", "file_list", "file_read"})
			answer, err := a.Run(context.Background(), "Build six project files, then check the outstanding requirement ORCHID-472 before completion.")
			var ce *TurnCeilingError
			if limit == 0 {
				if err != nil || answer != "fixture end" || mock.CallCount() != 10 {
					t.Fatalf("default error=%v n=%d", err, mock.CallCount())
				}
			} else if !errors.As(err, &ce) || ce.Used != 62802 || mock.CallCount() != 9 {
				t.Fatalf("explicit error=%v n=%d", err, mock.CallCount())
			}
			checkFiles := func() {
				t.Helper()
				for i, f := range files {
					b, e := os.ReadFile(filepath.Join(site, f))
					if e != nil || string(b) != expected[i] {
						t.Fatalf("mismatch for %s, len=%d err=%v", f, len(b), e)
					}
				}
			}
			checkFiles()
			msgs, _ := mem.RecentMessages(0)
			okWrites := 0
			for _, m := range msgs {
				if m.Role == "tool" && strings.Contains(m.Content, "wrote") {
					okWrites++
				}
			}
			t.Logf("verified 6 exact file bodies, write confirmations=%d local HTTP requests=%d final=%q ceiling_stop=%t", okWrites, mock.CallCount(), answer, ce != nil)
			if okWrites != 6 {
				t.Fatal("expected 6 successful file writes")
			}
			if err := a.Shutdown(); err != nil {
				t.Fatal(err)
			}
			if limit > 0 {
				b, store := e2eAgent(t, mock.URL(), state)
				defer b.Shutdown()
				b.cfg.PerTurnTokenCeiling = limit
				recovered, err := store.RecentMessages(0)
				if err != nil {
					t.Fatal(err)
				}
				raw, _ := json.Marshal(recovered)
				if !bytes.Contains(raw, []byte("ORCHID-472")) {
					t.Fatal("goal absent from reopened store")
				}
				if _, err := b.Run(context.Background(), "continue"); err != nil {
					t.Fatal(err)
				}
				reqs := mock.Requests()
				packet, _ := json.Marshal(reqs[len(reqs)-1].Body["messages"])
				present := bytes.Contains(packet, []byte("ORCHID-472"))
				checkFiles()
				t.Logf("after reopening: goal in FileStore=true in HTTP messages=%t index.html visible=%t 6 file contents unchanged", present, bytes.Contains(packet, []byte("index.html")))
				if !present {
					t.Error("lost outstanding requirement across restart on bare continue")
				}
			}
		})
	}
}
