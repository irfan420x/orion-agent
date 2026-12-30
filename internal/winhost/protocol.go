//go:build windows || orionpreview

package winhost

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/irfan/orion/internal/core"
	"github.com/irfan/orion/internal/permissions"
)

func (h *host) gate(web bool) *permissions.Gate {
	if !web || !h.interactive {
		return permissions.NewGate(nil, nil)
	}
	var gate *permissions.Gate
	var prompt sync.Mutex
	gate = permissions.NewGate(nil, func(ctx context.Context, req permissions.ApprovalRequest) error {
		// Serialize console access even when the provider emits a batch.
		prompt.Lock()
		defer prompt.Unlock()
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if req.Tool != "web_fetch" && req.Tool != "web_search" {
			return errors.New("tool unavailable")
		}
		if _, err := fmt.Fprintf(h.diag, "%s\nAllow this network call once? [y/N] ", terminalText(req.Summary())); err != nil {
			return err
		}
		yes := h.in.Scan() && strings.EqualFold(strings.TrimSpace(h.in.Text()), "y")
		gate.Resolve(req.ID, yes && ctx.Err() == nil, nil)
		return nil
	})
	return gate
}

type request struct {
	ID     string `json:"id"`
	Prompt string `json:"prompt"`
}

type response struct {
	ID     string `json:"id"`
	Answer string `json:"answer,omitempty"`
	Error  string `json:"error,omitempty"`
}

func parseRequest(line []byte) (request, error) {
	var r request
	invalid := errors.New("expected one JSON object with nonempty string id and prompt")
	if !utf8.Valid(line) || len(line) > maxLine {
		return r, invalid
	}
	d := json.NewDecoder(bytes.NewReader(line))
	tok, err := d.Token()
	if err != nil || tok != json.Delim('{') {
		return r, invalid
	}
	seen := map[string]bool{}
	for d.More() {
		k, err := d.Token()
		key, ok := k.(string)
		if err != nil || !ok || seen[key] {
			return request{}, invalid
		}
		seen[key] = true
		var s string
		if d.Decode(&s) != nil || strings.TrimSpace(s) == "" {
			return request{}, invalid
		}
		switch key {
		case "id":
			if len(s) > 128 {
				return request{}, invalid
			}
			r.ID = s
		case "prompt":
			r.Prompt = s
		default:
			return request{}, invalid
		}
	}
	if end, err := d.Token(); err != nil || end != json.Delim('}') || len(seen) != 2 || d.Decode(new(any)) != io.EOF {
		return request{}, invalid
	}
	return r, nil
}

// One isolated agent per request. Reuse only the provider client, never
// the previous input's history or its permission decisions.
func (h *host) serve(ctx context.Context, newSession func() (*core.Agent, error)) error {
	enc := json.NewEncoder(h.out)
	for h.in.Scan() {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		r, err := parseRequest(h.in.Bytes())
		res := response{ID: r.ID}
		if err == nil {
			var a *core.Agent
			a, err = newSession()
			if err != nil {
				return err
			}
			res.Answer, err = turn(ctx, a, r.Prompt)
		}
		if err != nil {
			res.Error = err.Error()
		}
		if err = enc.Encode(res); err != nil {
			return err
		}
	}
	return h.in.Err()
}
