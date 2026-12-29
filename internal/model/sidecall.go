package model

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"
)

// Side-call routing tiers (M-H5).
//
// Mechanical sub-tasks — memory selection, session extraction,
// summarisation, background review — do not need the owner's
// main model. When the owner configures a cheaper side-call
// tier (config side_calls), those calls run there first and
// escalate to the main model only when the cheap result fails
// its task validator (unparseable or low-confidence output) or
// the cheap provider errors. Escalation is bounded: exactly
// one retry, never a cascade, and a cancelled context never
// escalates. The main turn itself is never routed.
//
// RunSideCall is the shared mechanism; each caller supplies
// its task validator. The validator gates ONLY the cheap tier:
// the escalation result is accepted under the caller's normal
// downstream checks, exactly as a main-model result is today,
// so with escalation on and a cheap route distinct from main,
// routing cannot make a task stricter than it already was —
// it can only spend one extra cheap call before falling back
// to today's behaviour. Two configurations are stricter BY
// OWNER CHOICE or must be guarded by the caller: escalate=false
// makes the cheap result final, and a cheap route that IS the
// main route (SameRoute) must not be given a validator at all,
// because escalation is suppressed as an identical repeat and
// the cheap bar would become final.

// SideCallValidator judges a cheap-tier reply's content: a
// non-nil error means unparseable or low-confidence output and
// triggers escalation (when an escalation provider is given).
type SideCallValidator func(content string) error

// SideCallResult is one routed side call's outcome. Usage is
// the summed reported usage of EVERY attempt (cheap plus
// escalation), so metering never loses the cheap spend when
// escalation happens or fails. PrimaryErr records why the
// cheap tier was abandoned (nil when it served).
type SideCallResult struct {
	Response   *ChatResponse
	Usage      Usage
	Attempts   int
	Escalated  bool
	PrimaryErr error
}

// RunSideCall runs req on primary, validating the reply when
// validate is non-nil. On a primary provider error, nil
// response, or validator rejection it retries ONCE on
// escalation (when non-nil and distinct from primary and the
// context is still live). With escalation nil the primary
// result — success or failure — is final. Callers that are not
// routing pass primary=main, escalation=nil, validate=nil and
// get exactly one call with no validator; only the error
// wording for a nil response differs from calling Chat
// directly.
func RunSideCall(ctx context.Context, primary, escalation Provider, req ChatRequest, validate SideCallValidator) (SideCallResult, error) {
	if primary == nil {
		return SideCallResult{}, errors.New("model: side call with no provider")
	}
	res := SideCallResult{Attempts: 1}
	resp, err := primary.Chat(ctx, req)
	if resp != nil {
		res.Usage = resp.Usage
	}
	if err == nil && resp == nil {
		err = errors.New("model: side-call provider returned nil response")
	}
	if err == nil && validate != nil {
		err = validate(resp.Message.Content)
		if err != nil {
			err = fmt.Errorf("model: side-call result rejected: %w", err)
		}
	}
	if err == nil {
		res.Response = resp
		return res, nil
	}
	res.PrimaryErr = err
	if escalation == nil || SameRoute(primary, escalation) || ctx.Err() != nil {
		return res, err
	}
	// Bounded escalation: one attempt on the main model. Its
	// result is NOT put through the cheap-tier validator.
	res.Attempts = 2
	res.Escalated = true
	resp2, err2 := escalation.Chat(ctx, req)
	if resp2 != nil {
		res.Usage = addUsageSaturating(res.Usage, resp2.Usage)
	}
	if err2 == nil && resp2 == nil {
		err2 = errors.New("model: escalation provider returned nil response")
	}
	if err2 != nil {
		return res, err2
	}
	res.Response = resp2
	return res, nil
}

// SameRoute reports whether a and b are the same route, in
// which case escalation would only repeat the identical call
// at the identical price. Identity (same instance) or same
// provider name + same known model counts; unknown model
// names are treated as distinct (the caller built two
// providers on purpose). Callers use it BEFORE routing: a
// cheap tier on the main route is not routing at all and must
// run as the unconfigured single main-model call, with no
// cheap-tier validator (see the package comment above).
func SameRoute(a, b Provider) (same bool) {
	defer func() {
		// Interface equality panics on uncomparable dynamic
		// types; every provider in tree is a pointer, but a
		// hand-built fake need not be.
		if recover() != nil {
			same = false
		}
	}()
	if a == nil || b == nil {
		return false
	}
	if a == b {
		return true
	}
	if !strings.EqualFold(strings.TrimSpace(a.Name()), strings.TrimSpace(b.Name())) {
		return false
	}
	am, aok := ModelName(a)
	bm, bok := ModelName(b)
	return aok && bok && strings.TrimSpace(am) != "" &&
		strings.EqualFold(strings.TrimSpace(am), strings.TrimSpace(bm))
}

// addUsageSaturating sums two usage reports without wrapping:
// counts clamp at zero and saturate at MaxInt, mirroring the
// side-channel sanitiser in internal/core so a malformed
// provider report cannot turn the metered total negative.
func addUsageSaturating(a, b Usage) Usage {
	add := func(x, y int) int {
		if x < 0 {
			x = 0
		}
		if y < 0 {
			y = 0
		}
		if x > math.MaxInt-y {
			return math.MaxInt
		}
		return x + y
	}
	out := Usage{
		PromptTokens:             add(a.PromptTokens, b.PromptTokens),
		CompletionTokens:         add(a.CompletionTokens, b.CompletionTokens),
		TotalTokens:              add(a.TotalTokens, b.TotalTokens),
		PromptCacheHitTokens:     add(a.PromptCacheHitTokens, b.PromptCacheHitTokens),
		PromptCacheMissTokens:    add(a.PromptCacheMissTokens, b.PromptCacheMissTokens),
		EstimatedTokens:          add(a.EstimatedTokens, b.EstimatedTokens),
		CacheReported:            a.CacheReported || b.CacheReported,
		CacheCoveredPromptTokens: add(a.CoveredPrompt(), b.CoveredPrompt()),
		Source:                   CombineUsageSource(a.Source, b.Source),
	}
	return out
}
