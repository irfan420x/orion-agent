//go:build !windows

package main

// `orion room` (M-E7, P2-19): multi-agent rooms, CLI-only in this
// milestone — deliberately no Telegram surface. Rooms are opt-in
// (config rooms.enabled): create/say refuse while disabled, while
// list/transcript stay readable so an operator who flips the
// toggle off can still inspect what a room did.
//
// Members name configured providers ("ollama", "deepseek/model");
// each agent is built from its own provider entry at call time, so
// no secret is copied into the room store or shared between
// members. Room agents get no tools — the approval gate is
// unchanged because there is no tool-execution path in a room.

import (
	"context"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/irfan/orion/internal/config"
	"github.com/irfan/orion/internal/memory"
	"github.com/irfan/orion/internal/model"
	"github.com/irfan/orion/internal/room"
)

// roomAgentFactory builds the room Agent for a config. A var so
// tests inject a fake agent — the proof path never touches a live
// provider.
var roomAgentFactory = func(cfg *config.Config) room.Agent {
	return &providerRoomAgent{cfg: cfg}
}

func roomUsage() {
	fmt.Print(`Usage:
  orion room create <id> --lead <provider>[/<model>] --peer <name>=<provider>[/<model>] [--peer ...]
                         [--budget <tokens>] [--step-cap <n>] [--persona <name>=<text>]
  orion room list
  orion room say <id> "text"     run one round (lead assigns, peers answer, lead synthesises)
  orion room transcript <id>

Multi-agent rooms are opt-in: set "rooms": {"enabled": true} in
config. CLI-only; there is no Telegram surface. @mention a peer in
say text to route straight to them (deterministic router). The
per-room token budget is a hard bound (prompt estimate + capped
completion per call). A capped read-only memory snapshot is sent
to EVERY member's provider — including peers on other providers —
so only enable rooms with providers you trust with those facts.
`)
}

func cmdRoom(ctx context.Context, args []string) error {
	if len(args) > 0 && isHelpArg(args[0]) {
		roomUsage()
		return nil
	}
	if len(args) == 0 {
		return fmt.Errorf("room: usage: orion room create|list|say|transcript (try: orion room --help)")
	}
	cfg, err := config.Load("")
	if err != nil {
		return err
	}
	store := room.NewStore(filepath.Join(cfg.DataDir, "rooms"))
	switch args[0] {
	case "list":
		if len(args) > 1 {
			return fmt.Errorf("room list: takes no arguments")
		}
		entries, err := store.ListEntries()
		if err != nil {
			return err
		}
		if len(entries) == 0 {
			fmt.Println("no rooms (create one: orion room create <id> --lead <provider> --peer <name>=<provider>)")
			return nil
		}
		for _, e := range entries {
			if e.Err != nil {
				fmt.Printf("%s\tcorrupt\t%v\n", e.ID, e.Err)
				continue
			}
			r := e.Room
			fmt.Printf("%s\t%s\tmembers=%d\ttokens=%d/%d\n", r.ID, r.Status, len(r.Members), r.TokensUsed, r.TokenBudget)
		}
		return nil
	case "transcript":
		if len(args) != 2 {
			return fmt.Errorf("room transcript: usage: orion room transcript <id>")
		}
		r, msgs, err := store.Get(args[1])
		if err != nil {
			return err
		}
		fmt.Printf("room %s (%s, tokens %d/%d)\n", r.ID, r.Status, r.TokensUsed, r.TokenBudget)
		for _, m := range msgs {
			fmt.Println(formatRoomMessage(m))
		}
		return nil
	case "create", "say":
		if !cfg.RoomsEnabled() {
			return fmt.Errorf("room: multi-agent rooms are disabled (opt in with \"rooms\": {\"enabled\": true} in config)")
		}
		eng := &room.Engine{Store: store, Agent: roomAgentFactory(cfg)}
		if args[0] == "create" {
			return roomCreate(cfg, eng, args[1:])
		}
		return roomSay(ctx, cfg, eng, args[1:])
	default:
		return fmt.Errorf("room: unknown subcommand %q (try: create, list, say, transcript)", args[0])
	}
}

func roomCreate(cfg *config.Config, eng *room.Engine, args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("room create: usage: orion room create <id> --lead <provider>[/<model>] --peer <name>=<provider>[/<model>]")
	}
	r := room.Room{ID: args[0]}
	personas := map[string]string{}
	var leadSpec string
	type peerSpec struct{ name, spec string }
	var peers []peerSpec
	stepCap := 0
	for i := 1; i < len(args); i++ {
		next := func() (string, error) {
			if i+1 >= len(args) {
				return "", fmt.Errorf("room create: %s needs a value", args[i])
			}
			i++
			return args[i], nil
		}
		var err error
		var v string
		switch args[i] {
		case "--lead":
			if leadSpec, err = next(); err != nil {
				return err
			}
		case "--peer":
			if v, err = next(); err != nil {
				return err
			}
			name, spec, ok := strings.Cut(v, "=")
			if !ok || name == "" || spec == "" {
				return fmt.Errorf("room create: --peer wants <name>=<provider>[/<model>], got %q", v)
			}
			peers = append(peers, peerSpec{name, spec})
		case "--budget":
			if v, err = next(); err != nil {
				return err
			}
			if r.TokenBudget, err = strconv.Atoi(v); err != nil {
				return fmt.Errorf("room create: --budget %q is not a number", v)
			}
		case "--step-cap":
			if v, err = next(); err != nil {
				return err
			}
			if stepCap, err = strconv.Atoi(v); err != nil {
				return fmt.Errorf("room create: --step-cap %q is not a number", v)
			}
		case "--persona":
			if v, err = next(); err != nil {
				return err
			}
			name, text, ok := strings.Cut(v, "=")
			if !ok || name == "" {
				return fmt.Errorf("room create: --persona wants <name>=<text>, got %q", v)
			}
			personas[name] = text
		default:
			return fmt.Errorf("room create: unknown flag %q", args[i])
		}
	}
	if leadSpec == "" {
		return fmt.Errorf("room create: --lead <provider>[/<model>] is required")
	}
	if len(peers) == 0 {
		return fmt.Errorf("room create: at least one --peer <name>=<provider>[/<model>] is required")
	}
	lead, err := resolveRoomMember(cfg, "lead", room.RoleLead, leadSpec)
	if err != nil {
		return err
	}
	lead.StepCap = stepCap
	lead.Persona = personas["lead"]
	r.Members = append(r.Members, lead)
	for _, p := range peers {
		m, err := resolveRoomMember(cfg, p.name, room.RolePeer, p.spec)
		if err != nil {
			return err
		}
		m.StepCap = stepCap
		m.Persona = personas[p.name]
		r.Members = append(r.Members, m)
	}
	created, err := eng.Create(r)
	if err != nil {
		return err
	}
	fmt.Printf("room %s created (%s, budget %d tokens, members:", created.ID, created.Status, created.TokenBudget)
	for _, m := range created.Members {
		fmt.Printf(" %s/%s", m.Name, m.Role)
	}
	fmt.Println(")")
	return nil
}

func roomSay(ctx context.Context, cfg *config.Config, eng *room.Engine, args []string) error {
	if len(args) < 2 {
		return fmt.Errorf("room say: usage: orion room say <id> \"text\"")
	}
	// Read-only memory snapshot: facts are copied into the engine;
	// room agents hold no store handle and cannot write memory.
	// The snapshot (byte-capped by the engine: per-fact and total)
	// is sent to every member's provider, peers included.
	if store, err := memory.NewFileStore(cfg.DataDir); err == nil {
		if facts, err := store.ListFacts(); err == nil {
			total := 0
			for _, f := range facts {
				fact := f.Key + ": " + f.Value
				if len(eng.MemoryView) >= 50 || total+len(fact) > room.MaxMemoryViewBytes {
					break
				}
				total += len(fact)
				eng.MemoryView = append(eng.MemoryView, fact)
			}
		}
	}
	res, err := eng.Say(ctx, args[0], strings.Join(args[1:], " "))
	for _, m := range res.Messages {
		fmt.Println(formatRoomMessage(m))
	}
	if err != nil {
		return err
	}
	if res.Stopped != "" {
		fmt.Printf("room %s stopped (%s), tokens %d/%d\n", res.Room.ID, res.Stopped, res.Room.TokensUsed, res.Room.TokenBudget)
		return nil
	}
	fmt.Printf("tokens %d/%d\n", res.Room.TokensUsed, res.Room.TokenBudget)
	return nil
}

// resolveRoomMember turns "provider" or "provider/model" (model may
// itself contain slashes) into a Member, validating the provider
// is configured and resolving the model default. The member stores
// names only — never a key.
func resolveRoomMember(cfg *config.Config, name, role, spec string) (room.Member, error) {
	provider, modelName, _ := strings.Cut(spec, "/")
	provider = strings.TrimSpace(provider)
	modelName = strings.TrimSpace(modelName)
	entry, ok := roomProviderEntry(cfg, provider)
	if !ok {
		return room.Member{}, fmt.Errorf("room create: provider %q is not configured", provider)
	}
	if modelName == "" {
		modelName = strings.TrimSpace(entry.Model)
	}
	if modelName == "" {
		modelName = strings.TrimSpace(cfg.Model)
	}
	if modelName == "" {
		return room.Member{}, fmt.Errorf("room create: provider %q has no model (use %s/<model>)", provider, provider)
	}
	return room.Member{Name: name, Role: role, Provider: provider, Model: modelName}, nil
}

func roomProviderEntry(cfg *config.Config, name string) (config.ProviderConfig, bool) {
	for key, p := range cfg.Providers {
		if strings.EqualFold(key, name) {
			if strings.TrimSpace(p.Name) == "" {
				p.Name = key
			}
			return p, true
		}
	}
	return config.ProviderConfig{}, false
}

func formatRoomMessage(m room.Message) string {
	var b strings.Builder
	fmt.Fprintf(&b, "#%d [%s] %s", m.Seq, m.Kind, m.Agent)
	if m.To != "" {
		fmt.Fprintf(&b, " -> @%s", m.To)
	}
	if m.Model != "" {
		fmt.Fprintf(&b, " (%s/%s, %d tok", m.Provider, m.Model, m.TotalTokens)
		if m.Estimated {
			b.WriteString(", estimated")
		}
		b.WriteString(")")
	}
	fmt.Fprintf(&b, ": %s", m.Content)
	return b.String()
}

// providerRoomAgent is the real Agent: each member's provider is
// built from its own configured entry (its own credential pool —
// nothing is shared between members or persisted in the room), the
// persona + protocol + read-only memory snapshot form the system
// prompt, and NO tools are offered.
type providerRoomAgent struct{ cfg *config.Config }

func (a *providerRoomAgent) Reply(ctx context.Context, m room.Member, history []room.Message, prompt string, memoryView []string, maxTokens int) (room.Reply, error) {
	entry, ok := roomProviderEntry(a.cfg, m.Provider)
	if !ok {
		return room.Reply{}, fmt.Errorf("provider %q is not configured", m.Provider)
	}
	// The member's explicit model is a pin (M-H4 pin rule):
	// free_pool is deliberately not passed, so a room member
	// runs exactly the model it names.
	provider, err := model.NewProvider(model.ProviderConfig{
		Name: entry.Name, APIKey: entry.APIKey, APIKeys: entry.APIKeys,
		BaseURL: entry.BaseURL, Model: m.Model,
	})
	if err != nil {
		return room.Reply{}, err
	}
	var sys strings.Builder
	fmt.Fprintf(&sys, "You are @%s, the %s in a multi-agent room. ", m.Name, m.Role)
	if m.Persona != "" {
		sys.WriteString(m.Persona + " ")
	}
	if m.Role == room.RoleLead {
		sys.WriteString("To delegate a sub-question to a peer, reply with exactly one line: ASSIGN @peer: question. " +
			"Otherwise reply with your final answer prefixed by ANSWER:. After a peer answers, synthesise the final answer (ANSWER:) or assign a further sub-question.")
	} else {
		sys.WriteString("Answer the question you are given directly and concisely; the lead will synthesise.")
	}
	sys.WriteString(" You have no tools in this room.")
	if len(memoryView) > 0 {
		sys.WriteString("\n\nRead-only memory snapshot:\n- " + strings.Join(memoryView, "\n- "))
	}
	msgs := []model.Message{{Role: "system", Content: sys.String()}}
	for _, h := range history {
		role := "user"
		if h.Agent == m.Name {
			role = "assistant"
		}
		msgs = append(msgs, model.Message{Role: role, Content: fmt.Sprintf("[%s @%s] %s", h.Kind, h.Agent, h.Content)})
	}
	msgs = append(msgs, model.Message{Role: "user", Content: prompt})
	// Hard budget: completion capped at remaining budget minus the
	// engine's prompt estimate.
	resp, err := provider.Chat(ctx, model.ChatRequest{Messages: msgs, MaxTokens: maxTokens})
	if err != nil {
		return room.Reply{}, err
	}
	return room.Reply{
		Content: resp.Message.Content, Provider: m.Provider, Model: m.Model,
		Usage: resp.Usage, ToolCalls: resp.Message.ToolCalls,
	}, nil
}
