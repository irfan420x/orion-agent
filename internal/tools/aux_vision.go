package tools

// Aux vision routing: when the main model cannot see images
// (e.g. or-free), screenshot/ground still capture first — after
// the sensitive-window refusal — then route the image to a
// configured vision model and return its text description. The
// main model never receives image bytes, so none enter history.
// Denial happens only when no vision route exists at all.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/irfan/orion/internal/model"
)

// AuxVisionDeps is the resolved aux-vision route, converted from
// config by the app. Zero value = no route.
type AuxVisionDeps struct {
	Provider string
	Model    string
	// RouteKey is the opaque cooldown identity of this route:
	// a hash of its endpoint and credential(s), built by
	// AuxVisionRouteKey. It is deliberately NOT the provider or
	// model name (F33): a same-named route with a fresh key or a
	// different endpoint is a different route and must never be
	// benched by another route's 401/402, while the same
	// endpoint+credential under any name is the same dead route.
	// Empty = no identity, never benched (manual/test wiring).
	// The raw credential is never stored here or in the cache.
	RouteKey string
	Describe func(ctx context.Context, image []byte, mimeType, prompt string) (string, model.Usage, error)
	// Fallbacks are further vision routes tried in order when
	// this route errors or returns an empty description (token
	// P5: one empty-content response used to kill vision for the
	// turn and force repeated ground calls). Nil = single route,
	// the old behaviour.
	Fallbacks []AuxVisionDeps
}

func (d AuxVisionDeps) available() bool { return d.Describe != nil }

// AuxVisionRouteKey builds a route's cooldown identity from its
// endpoint and credential(s). Only the SHA-256 hash is returned
// and stored — the secret itself never enters the cache, logs,
// or error text. Endpoint spelling is normalised (trimmed, no
// trailing slash) so the same endpoint written two ways is one
// route; changing the endpoint or any credential is a new route.
func AuxVisionRouteKey(endpoint string, credentials ...string) string {
	h := sha256.New()
	h.Write([]byte(strings.TrimRight(strings.TrimSpace(endpoint), "/")))
	for _, c := range credentials {
		if c = strings.TrimSpace(c); c == "" {
			continue
		}
		h.Write([]byte{0})
		h.Write([]byte(c))
	}
	return hex.EncodeToString(h.Sum(nil))
}

// Route-scoped cooldown (F33): a route that fails auth (401/403)
// or billing (402) is benched for its failover class's cooldown
// (5m / 60m, model.FailoverClass.Cooldown) instead of being
// retried at full timeout on every screenshot/ground call. Only
// those classes bench: a transient or empty-description failure
// says nothing about the credential, so the route stays live.
// The cache is keyed solely by RouteKey, bounded, and expired
// entries are evicted on access.
const auxVisionCooldownMax = 64

var (
	auxVisionCooldownMu sync.Mutex
	auxVisionCooldowns  = map[string]time.Time{} // RouteKey -> benched until
	auxVisionNow        = time.Now               // test seam
)

// auxVisionCooledUntil reports whether routeKey is benched now.
func auxVisionCooledUntil(routeKey string) (time.Time, bool) {
	if routeKey == "" {
		return time.Time{}, false
	}
	now := auxVisionNow()
	auxVisionCooldownMu.Lock()
	defer auxVisionCooldownMu.Unlock()
	until, ok := auxVisionCooldowns[routeKey]
	if !ok {
		return time.Time{}, false
	}
	if !now.Before(until) {
		delete(auxVisionCooldowns, routeKey)
		return time.Time{}, false
	}
	return until, true
}

// auxVisionBench records a cooldown for routeKey after an
// auth/billing failure. Other classes never bench.
func auxVisionBench(routeKey string, err error) {
	if routeKey == "" {
		return
	}
	class := model.ClassifyProviderError(err)
	if class != model.FailoverAuth && class != model.FailoverBilling {
		return
	}
	now := auxVisionNow()
	until := now.Add(class.Cooldown())
	auxVisionCooldownMu.Lock()
	defer auxVisionCooldownMu.Unlock()
	for k, exp := range auxVisionCooldowns {
		if !now.Before(exp) {
			delete(auxVisionCooldowns, k)
		}
	}
	if _, exists := auxVisionCooldowns[routeKey]; !exists && len(auxVisionCooldowns) >= auxVisionCooldownMax {
		// Bound the cache: evict the entry expiring soonest.
		var soonestKey string
		var soonest time.Time
		for k, exp := range auxVisionCooldowns {
			if soonestKey == "" || exp.Before(soonest) {
				soonestKey, soonest = k, exp
			}
		}
		delete(auxVisionCooldowns, soonestKey)
	}
	auxVisionCooldowns[routeKey] = until
}

// auxVisionClearBench drops any bench after a success (the route
// proved itself live, e.g. balance topped up mid-cooldown race).
func auxVisionClearBench(routeKey string) {
	if routeKey == "" {
		return
	}
	auxVisionCooldownMu.Lock()
	delete(auxVisionCooldowns, routeKey)
	auxVisionCooldownMu.Unlock()
}

func resetAuxVisionCooldownsForTest() {
	auxVisionCooldownMu.Lock()
	auxVisionCooldowns = map[string]time.Time{}
	auxVisionCooldownMu.Unlock()
}

const auxVisionTimeout = 90 * time.Second

// auxDescriptionMaxChars caps the description resent on every
// later step of the turn (token P5): 3000 chars is ~750 tokens,
// down from 8000.
const auxDescriptionMaxChars = 3000

const screenshotDescribePrompt = "Describe this desktop screenshot for a text-only assistant that cannot see it. " +
	"Name the visible windows/apps, transcribe the important visible text exactly, and note the layout, " +
	"buttons, fields and anything that looks like an error, dialog or prompt. Be concrete and complete; do not guess text you cannot read."

const groundDescribePrompt = "Describe this desktop screenshot for a text-only assistant that cannot see it. " +
	"Numbered markers label interactive elements. Name the visible windows/apps, transcribe the important visible text exactly, " +
	"and for each marker number say what element it labels. Note errors, dialogs or prompts. Do not guess text you cannot read."

// mainModelBlind reports whether ctx is marked with a known
// non-vision main model. Unknown (unmarked) is not blind: the
// old behaviour (return the image) stands.
func mainModelBlind(ctx context.Context) bool {
	_, _, capable, known := VisionInfoFromContext(ctx)
	return known && !capable
}

func noVisionRouteError(ctx context.Context, tool string) error {
	provider, modelName, _, _ := VisionInfoFromContext(ctx)
	return fmt.Errorf("the current model %s/%s cannot see images and no aux vision route is configured: %s captured the screen but cannot describe it — set \"aux_vision\": {\"provider\": \"<provider>\", \"model\": \"<vision-model>\"} in config.json (or configure a vision-capable provider such as deepseek-flash), or switch to a vision-capable main model", provider, modelName, tool)
}

// describeWithAux runs the aux call under its own timeout and
// caps the description. On error or an empty description it
// falls through to aux.Fallbacks in order (token P5); usage is
// summed across every attempt and returned even on total
// failure so the caller can count the spend. The returned route
// is the one that actually described, or the last one tried on
// failure; the failure error names every route tried.
func describeWithAux(ctx context.Context, aux AuxVisionDeps, image []byte, mimeType, prompt string) (string, *model.Usage, AuxVisionDeps, error) {
	routes := append([]AuxVisionDeps{aux}, aux.Fallbacks...)
	total := model.Usage{}
	var failures []string
	for _, route := range routes {
		if route.Describe == nil {
			continue
		}
		if until, cooled := auxVisionCooledUntil(route.RouteKey); cooled {
			failures = append(failures, fmt.Sprintf("%s/%s: cooling down after an auth/billing failure until %s",
				route.Provider, route.Model, until.UTC().Format(time.RFC3339)))
			continue
		}
		cctx, cancel := context.WithTimeout(ctx, auxVisionTimeout)
		desc, usage, err := route.Describe(cctx, image, mimeType, prompt)
		cancel()
		total.Add(usage)
		if err == nil {
			desc = strings.TrimSpace(desc)
			if desc == "" {
				err = fmt.Errorf("returned an empty description")
			}
		}
		if err != nil {
			auxVisionBench(route.RouteKey, err)
			failures = append(failures, fmt.Sprintf("%s/%s: %v", route.Provider, route.Model, err))
			continue
		}
		auxVisionClearBench(route.RouteKey)
		if r := []rune(desc); len(r) > auxDescriptionMaxChars {
			desc = string(r[:auxDescriptionMaxChars]) + "\n[description truncated]"
		}
		return desc, &total, route, nil
	}
	return "", &total, routes[len(routes)-1],
		fmt.Errorf("aux vision failed on every route (%s)", strings.Join(failures, "; "))
}

type rawCaptureContextKey struct{}

// withRawCapture marks ground's embedded capture: return the raw
// image to ground (which aux-describes the annotated image
// itself) instead of routing here.
func withRawCapture(ctx context.Context) context.Context {
	return context.WithValue(ctx, rawCaptureContextKey{}, true)
}

func rawCaptureFromContext(ctx context.Context) bool {
	v, _ := ctx.Value(rawCaptureContextKey{}).(bool)
	return v
}
