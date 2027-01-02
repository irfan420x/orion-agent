//go:build windows || orionpreview

// Package winhost wires the native Windows preview to the shared Orion
// agent, provider and permission gate. Keep this package testable on Linux.
package winhost

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"runtime"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/irfan/orion/internal/config"
	"github.com/irfan/orion/internal/core"
	"github.com/irfan/orion/internal/memory"
	"github.com/irfan/orion/internal/model"
	"github.com/irfan/orion/internal/security"
	"github.com/irfan/orion/internal/tools"
	"github.com/irfan/orion/internal/version"
)

const maxLine = 64 << 10

type host struct {
	in          *bufio.Scanner
	out, diag   io.Writer
	interactive bool
	provider    func(model.ProviderConfig) (model.Provider, error)
	getenv      func(string) string
}

func Main(ctx context.Context, daemon bool, interactive bool) int {
	h := host{bufio.NewScanner(os.Stdin), os.Stdout, os.Stderr, interactive, model.NewProvider, os.Getenv}
	if err := h.run(ctx, daemon, os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "Orion:", terminalText(err.Error()))
		return 1
	}
	return 0
}

// Remote text must not issue console escape sequences or rewrite the prompt.
func terminalText(s string) string {
	return strings.Map(func(r rune) rune {
		if r != '\n' && r != '\t' && (unicode.IsControl(r) || unicode.In(r, unicode.Bidi_Control)) {
			return -1
		}
		return r
	}, security.RedactSecrets(s))
}

func settings(get func(string) string) (model.ProviderConfig, error) {
	p := model.ProviderConfig{Name: strings.ToLower(strings.TrimSpace(get("ORION_PROVIDER"))), Model: strings.TrimSpace(get("ORION_MODEL"))}
	pool := strings.TrimSpace(get("ORION_FREE_POOL"))
	if pool != "" && pool != "0" && pool != "1" {
		return p, errors.New("ORION_FREE_POOL must be 0 or 1")
	}
	if pool == "1" && p.Name != "openrouter" {
		return p, errors.New("ORION_FREE_POOL requires ORION_PROVIDER=openrouter")
	}
	switch p.Name {
	case "", "ollama":
		p.Name = "ollama"
		if p.Model == "" {
			p.Model = "llama3.1"
		}
	case "or-free":
		if p.Model == "" {
			p.Model = "or-free"
		}
	case "openrouter", "openai", "anthropic", "deepseek":
		p.APIKey = strings.TrimSpace(get("ORION_API_KEY"))
		if p.APIKey == "" {
			return p, errors.New("the selected provider requires ORION_API_KEY")
		}
		p.FreePool.Enabled = pool == "1"
		if p.FreePool.Enabled {
			if p.Model != "" {
				return p, errors.New("clear ORION_MODEL to use the OpenRouter free pool")
			}
		} else if p.Model == "" {
			return p, errors.New("set ORION_MODEL explicitly for a hosted provider")
		}
	default:
		return p, errors.New("unsupported ORION_PROVIDER (use ollama, or-free, openrouter, openai, anthropic or deepseek)")
	}
	return p, nil
}

func (h *host) run(ctx context.Context, daemon bool, args []string) error {
	h.in.Buffer(make([]byte, 4096), maxLine+2)
	usage := "orion [version | doctor | tools | run [--web] <prompt> | chat [--web]]"
	if daemon {
		usage = "oriond [version | doctor | tools | stdio]"
	}
	if len(args) == 0 || args[0] == "--help" || args[0] == "help" {
		fmt.Fprintln(h.out, usage)
		return nil
	}
	op, args := args[0], args[1:]
	if op == "version" && len(args) == 0 {
		fmt.Fprintln(h.out, version.String(), "Windows preview")
		return nil
	}
	if op == "doctor" || op == "tools" {
		if len(args) != 0 {
			return errors.New(usage)
		}
		return h.inspect(ctx, op)
	}
	if daemon && op != "stdio" || !daemon && op != "run" && op != "chat" {
		return errors.New(usage)
	}
	web := !daemon && len(args) > 0 && args[0] == "--web"
	if web {
		if !h.interactive {
			return errors.New("--web requires a console for approval of each request")
		}
		args = args[1:]
	}
	if (op == "run" && len(args) == 0) || (op != "run" && len(args) > 0) {
		return errors.New(usage)
	}
	pc, err := settings(h.getenv)
	if err != nil {
		return err
	}
	provider, err := h.provider(pc)
	if err != nil {
		return errors.New("provider initialization failed, check the selected provider and model")
	}
	// Do not load Linux state, hooks, automatic fallback providers or secrets
	// from the working directory. Provider credentials stay in the client.
	cfg := config.Config{DefaultProvider: pc.Name, Model: pc.Model, MaxSteps: 10, TimeoutSeconds: 90,
		MaxToolResultBytes: config.DefaultMaxToolResultBytes, MaxHistoryTokens: 16384}
	newSession := func() (*core.Agent, error) {
		reg, err := tools.PortableRegistry(web)
		if err != nil {
			return nil, err
		}
		a, err := core.NewAgent(&cfg, provider, reg, memory.NewEphemeralStore())
		if err != nil {
			return nil, err
		}
		gate := h.gate(web)
		gate.SetToolClasses(reg.ToolClasses())
		a.SetPermissionGate(gate)
		a.SetRolePrompt("Windows preview. Use only the tools offered in this request. No shell, files, desktop, interactive browser, MCP, scheduling or persistent memory. Report unavailable actions honestly.")
		return a, nil
	}
	if daemon {
		return h.serve(ctx, newSession)
	}
	a, err := newSession()
	if err != nil {
		return err
	}
	if op == "run" {
		reply, err := turn(ctx, a, strings.Join(args, " "))
		if err == nil {
			_, err = fmt.Fprintln(h.out, terminalText(reply))
		}
		return err
	}
	for ctx.Err() == nil {
		if h.interactive {
			fmt.Fprint(h.diag, "orion> ")
		}
		if !h.in.Scan() {
			return h.in.Err()
		}
		line := strings.TrimSpace(h.in.Text())
		switch line {
		case "":
			continue
		case "/exit", "/quit":
			return nil
		case "/reset":
			a, err = newSession()
			if err != nil {
				return err
			}
			continue
		}
		reply, err := turn(ctx, a, line)
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			// turn returns bounded diagnostics. Never resend a failed prompt.
			if _, werr := fmt.Fprintln(h.diag, terminalText(err.Error())); werr != nil {
				return werr
			}
			continue
		}
		if _, err = fmt.Fprintln(h.out, terminalText(reply)); err != nil {
			return err
		}
	}
	return ctx.Err()
}

func turn(ctx context.Context, a *core.Agent, prompt string) (string, error) {
	if len(prompt) > maxLine || !utf8.ValidString(prompt) || strings.TrimSpace(prompt) == "" {
		return "", errors.New("expected a nonempty UTF-8 prompt up to 64 KiB")
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	reply, err := a.Run(ctx, prompt)
	if err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		// Provider errors may include request or response bodies.
		return "", errors.New("agent turn failed, check provider availability, credentials and model tool support")
	}
	return reply, nil
}

func (h *host) inspect(ctx context.Context, op string) error {
	r, err := tools.PortableRegistry(op == "tools" && h.interactive)
	if err != nil {
		return err
	}
	if op == "tools" {
		for _, t := range r.List() {
			note := ""
			if !portableLocal(t.Name()) {
				note = " (--web, console approval required)"
			}
			fmt.Fprintln(h.out, t.Name()+note)
		}
		return nil
	}
	result, err := r.Execute(ctx, "calculator", []byte(`{"expression":"21+21"}`))
	if err != nil || result != "21+21 = 42" {
		return errors.New("calculator self-check failed")
	}
	fmt.Fprintf(h.out, "Orion Windows preview %s/%s\nOffline calculator: 42\nSession memory: in process\nExternal processes, desktop, MCP and interactive browser: disabled\n", runtime.GOOS, runtime.GOARCH)
	return nil
}

func portableLocal(name string) bool { return name == "calculator" || name == "datetime" }
