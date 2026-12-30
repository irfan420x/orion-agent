//go:build windows || orionpreview

package winhost

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/irfan/orion/internal/model"
	"github.com/irfan/orion/internal/tools"
)

func fixture(input string, out io.Writer) *host {
	return &host{in: bufio.NewScanner(strings.NewReader(input)), out: out, diag: io.Discard,
		getenv: func(string) string { return "" },
		provider: func(model.ProviderConfig) (model.Provider, error) {
			return nil, errors.New("unexpected network provider")
		}}
}

func TestPreviewOffline(t *testing.T) {
	for _, tc := range []struct{ op, expected string }{{"doctor", "Offline calculator: 42"}, {"tools", "calculator\ndatetime\n"}, {"version", "Windows preview"}} {
		var out bytes.Buffer
		h := fixture("", &out)
		if err := h.run(t.Context(), false, []string{tc.op}); err != nil || !strings.Contains(out.String(), tc.expected) {
			t.Errorf("%s: %v %q", tc.op, err, out.String())
		}
	}
	for _, web := range []bool{false, true} {
		r, err := tools.PortableRegistry(web)
		if err != nil {
			t.Fatal(err)
		}
		expected := 2
		if web {
			expected = 4
		}
		if len(r.List()) != expected {
			t.Fatalf("unexpected registry %v", r.List())
		}
		for _, name := range []string{"shell_exec", "code_exec", "browser", "launch", "file_write", "input", "screenshot", "mcp__live__click"} {
			if _, ok := r.Get(name); ok {
				t.Fatal(name)
			}
		}
	}
	if out := terminalText("\x1b[2JHello\r\u202e"); out != "[2JHello" {
		t.Fatal(out)
	}
}

func TestPreviewApprovals(t *testing.T) {
	h := fixture("y\nn\n", io.Discard)
	if err := h.run(t.Context(), false, []string{"chat", "--web"}); err == nil || !strings.Contains(err.Error(), "console") {
		t.Fatal(err)
	}
	h.interactive = true
	g := h.gate(true)
	for _, want := range []bool{true, false, false} {
		ok, reason, _ := g.Check(t.Context(), "web_fetch", `{"url":"https://example.org"}`)
		if ok != want {
			t.Fatalf("approval=%v want=%v: %s", ok, want, reason)
		}
	}
	if ok, _, _ := g.Check(t.Context(), "shell_exec", `{"command":"echo hello"}`); ok {
		t.Fatal("shell allowed")
	}
}

func TestPreviewSettings(t *testing.T) {
	env := map[string]string{"ORION_PROVIDER": "openrouter", "ORION_API_KEY": "key-for-offline-test", "ORION_FREE_POOL": "1"}
	get := func(k string) string { return env[k] }
	cfg, err := settings(get)
	if err != nil || !cfg.FreePool.Enabled || cfg.Name != "openrouter" {
		t.Fatal("free pool misconfigured")
	}
	env["ORION_MODEL"] = "explicit"
	if _, err := settings(get); err == nil {
		t.Fatal("ambiguous route accepted")
	}
	env["ORION_PROVIDER"] = "ollama"
	if _, err := settings(get); err == nil {
		t.Fatal("free pool flag silently ignored")
	}
	delete(env, "ORION_FREE_POOL")
	cfg, err = settings(get)
	if err != nil || cfg.APIKey != "" {
		t.Fatal("local endpoint received a hosted key")
	}
}

func TestPreviewStdio(t *testing.T) {
	for _, bad := range []string{`{"id":"a","id":"b","prompt":"x"}`, `{"id":"a","prompt":"x","tool":"shell_exec"}`, `{"id":"a","prompt":"x"} {}`, `{"id":"","prompt":"x"}`, `{"id":"a","prompt":123}`, string([]byte{255})} {
		if _, err := parseRequest([]byte(bad)); err == nil {
			t.Errorf("accepted invalid request: %q", bad)
		}
	}
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Messages []struct{ Role, Content string }
			Tools    []struct{ Function struct{ Name string } }
		}
		if r.URL.Path != "/api/chat" || json.NewDecoder(r.Body).Decode(&body) != nil || len(body.Messages) == 0 {
			t.Error("invalid Ollama request")
			w.WriteHeader(400)
			return
		}
		for _, tool := range body.Tools {
			if !portableLocal(tool.Function.Name) {
				t.Errorf("unexpected tool: %s", tool.Function.Name)
			}
		}
		last := body.Messages[len(body.Messages)-1]
		w.Header().Set("Content-Type", "application/json")
		switch calls.Add(1) {
		case 1:
			if !strings.Contains(last.Content, "বাংলা") || len(body.Tools) != 2 {
				t.Errorf("first prompt or tool menu lost: %v %v", last, body.Tools)
			}
			fmt.Fprintln(w, `{"done":true,"message":{"role":"assistant","tool_calls":[{"function":{"name":"calculator","arguments":{"expression":"21+21"}}}]}}`)
		case 2:
			if last.Role != "tool" || !strings.Contains(last.Content, "42") {
				t.Errorf("missing real tool result: %v", last)
			}
			fmt.Fprintln(w, `{"done":true,"message":{"role":"assistant","content":"উত্তর 42"}}`)
		default:
			for _, m := range body.Messages {
				if m.Role == "tool" || (m.Role == "user" && strings.Contains(m.Content, "বাংলা")) {
					t.Error("request history leaked")
				}
			}
			fmt.Fprintln(w, `{"done":true,"message":{"role":"assistant","content":"done"}}`)
		}
	}))
	defer srv.Close()
	var out bytes.Buffer
	h := fixture("bad json\n"+`{"id":"a","prompt":"Calculate 21 plus 21 in বাংলা"}`+"\r\n"+`{"id":"b","prompt":"Give me the result"}`+"\n", &out)
	h.provider = func(cfg model.ProviderConfig) (model.Provider, error) {
		cfg.BaseURL = srv.URL
		return model.NewProvider(cfg)
	}
	if err := h.run(context.Background(), true, []string{"stdio"}); err != nil {
		t.Fatal(err)
	}
	dec := json.NewDecoder(&out)
	var bad, a, b response
	if dec.Decode(&bad) != nil || bad.Error == "" || dec.Decode(&a) != nil || a.ID != "a" || !strings.Contains(a.Answer, "42") || dec.Decode(&b) != nil || b.ID != "b" || b.Answer != "done" || calls.Load() != 3 {
		t.Fatalf("unexpected responses: %+v %+v %+v calls=%d", bad, a, b, calls.Load())
	}
}
