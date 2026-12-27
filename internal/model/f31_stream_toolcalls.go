package model

import (
	"bytes"
	"encoding/json"
	"io"
	"sort"
	"strings"
)

// F31 (stability plan, Phase 0 STILL-OPEN at main 3dbb7d67): streamed
// tool-call fragments were merged by index alone, with a missing index
// indistinguishable from 0 (Index int). The a,b,b no-index sequence
// collapsed into one call (ID overwritten to b, arguments concatenated
// across calls), same-index/different-ID interleaving was conflated,
// and a stream cut mid-call still returned its calls for execution.
//
// Fix: Index is *int (missing != 0). Fragments join by present index
// AND ID: an exact (index, ID) pair, an ID whose call has no index
// yet, or an index whose call has no ID yet. A fragment that cannot
// be attributed to exactly one call (bare fragment with several
// candidates, ID-less fragment at a multi-ID index, ID shared by
// several calls) marks every candidate invalid. A name conflict on
// one call invalidates it. At stream end only calls with a name and
// arguments forming exactly one JSON object (or empty/null, the
// no-arguments shape core accepts) are returned; a truncated stream
// (no finish_reason and no [DONE]) returns no calls at all, however
// complete they look — more fragments may have been coming.
// Out-of-range indices keep the idxcap639 drop; the accumulator no
// longer pads, and total accumulated calls are capped so ID spam
// cannot grow it without bound.

const maxStreamToolCallsF31 = 1024

type streamToolCallF31 struct {
	id      string
	index   *int
	name    string
	args    string
	invalid bool
}

type streamToolCallAccF31 struct {
	calls    []*streamToolCallF31
	overflow bool
}

func (a *streamToolCallAccF31) hasNamed() bool {
	for _, c := range a.calls {
		if strings.TrimSpace(c.name) != "" {
			return true
		}
	}
	return false
}

// merge folds one SSE delta's tool calls into the accumulator.
func (a *streamToolCallAccF31) merge(deltas []openAIToolCall) {
	for _, d := range deltas {
		idx := d.Index
		if idx != nil && *idx < 0 {
			idx = nil // negative is not a present index; join by ID
		}
		if idx != nil && !validStreamIndex639(*idx) {
			continue // idxcap639: server-controlled index, drop whole
		}
		target := a.resolve(idx, d.ID)
		if target == nil {
			continue // ambiguous fragment: candidates marked invalid
		}
		if d.ID != "" {
			target.id = d.ID
		}
		if idx != nil && target.index == nil {
			v := *idx
			target.index = &v
		}
		if d.Function.Name != "" {
			if target.name == "" {
				target.name = d.Function.Name
			} else if target.name != d.Function.Name {
				target.invalid = true // name conflict: ambiguous call
			}
		}
		target.args += d.Function.Arguments
	}
}

// resolve finds the one call a fragment belongs to, creating it when
// the fragment starts a new call. It returns nil when attribution is
// ambiguous, after marking every candidate invalid so none executes.
func (a *streamToolCallAccF31) resolve(idx *int, id string) *streamToolCallF31 {
	var byID, byIndex []*streamToolCallF31
	for _, c := range a.calls {
		if id != "" && c.id == id {
			byID = append(byID, c)
		}
		if idx != nil && c.index != nil && *c.index == *idx {
			byIndex = append(byIndex, c)
		}
	}
	switch {
	case idx != nil && id != "":
		for _, c := range byID {
			if c.index != nil && *c.index == *idx {
				return c // exact (index, ID) pair
			}
		}
		for _, c := range byID {
			if c.index == nil {
				return c // ID known, index arrives now
			}
		}
		for _, c := range byIndex {
			if c.id == "" {
				return c // index known, ID arrives now
			}
		}
		// Same index/different ID or same ID/different index: a
		// distinct call (interleaving), not a merge.
	case id != "":
		if len(byID) == 1 {
			return byID[0]
		}
		if len(byID) > 1 {
			markInvalidF31(byID)
			return nil
		}
	case idx != nil:
		if len(byIndex) == 1 {
			return byIndex[0]
		}
		if len(byIndex) > 1 {
			markInvalidF31(byIndex)
			return nil
		}
	default: // bare fragment: no index, no ID
		if len(a.calls) == 1 {
			return a.calls[0]
		}
		if len(a.calls) > 1 {
			markInvalidF31(a.calls)
			return nil
		}
	}
	if len(a.calls) >= maxStreamToolCallsF31 {
		a.overflow = true
		return nil
	}
	c := &streamToolCallF31{}
	a.calls = append(a.calls, c)
	return c
}

func markInvalidF31(calls []*streamToolCallF31) {
	for _, c := range calls {
		c.invalid = true
	}
}

// finalize returns the calls safe to execute. complete is false for a
// truncated stream, which returns no calls. Invalid, nameless, and
// incomplete/non-object-JSON calls are dropped, never executed.
func (a *streamToolCallAccF31) finalize(complete bool) []ToolCall {
	if !complete || a.overflow {
		return nil
	}
	var kept []*streamToolCallF31
	for _, c := range a.calls {
		if c.invalid || strings.TrimSpace(c.name) == "" {
			continue
		}
		if !validStreamArgumentsF31(c.args) {
			continue
		}
		kept = append(kept, c)
	}
	// Fully indexed streams keep index order even when deltas
	// arrived out of order; anything else keeps arrival order.
	allIndexed := len(kept) > 0
	for _, c := range kept {
		if c.index == nil {
			allIndexed = false
			break
		}
	}
	if allIndexed {
		sort.SliceStable(kept, func(i, j int) bool { return *kept[i].index < *kept[j].index })
	}
	out := make([]ToolCall, 0, len(kept))
	for _, c := range kept {
		out = append(out, ToolCall{ID: c.id, Name: c.name, Arguments: c.args})
	}
	return out
}

// validStreamArgumentsF31 mirrors core's parseToolArguments contract:
// empty or null means no arguments; otherwise exactly one JSON object
// with no trailing data.
func validStreamArgumentsF31(args string) bool {
	trimmed := strings.TrimSpace(args)
	if trimmed == "" || trimmed == "null" {
		return true
	}
	dec := json.NewDecoder(bytes.NewReader([]byte(trimmed)))
	var v any
	if err := dec.Decode(&v); err != nil {
		return false
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		return false
	}
	_, ok := v.(map[string]any)
	return ok
}
