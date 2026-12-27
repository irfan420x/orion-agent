// Package tools — location tools: place_search, place_nearby,
// geocode, reverse_geocode and route (owner order 2026-12-15).
//
// The tools sit on a provider interface (locationProvider) so a
// Google-backed provider can slot in later without touching the
// tool surface. The first backend is free and keyless
// OpenStreetMap: Nominatim for search/geocode/reverse, Overpass
// for nearby POIs by category, OSRM (the OSM.de routing instances,
// which serve foot/bike/car profiles) for routes.
//
// Ground rules, enforced here rather than promised:
//
//   - Fixed provider hosts only. Every URL is built from a
//     compile-time base constant plus escaped query parameters;
//     user/model input is only ever a query value, never a host,
//     path or Overpass QL fragment (categories resolve through an
//     allowlist table to fixed tag filters). Requests route
//     through the same fetchSession SSRF guard as web_fetch
//     (resolve once, validate public, pin the dial, trusted
//     egress CIDRs honoured), and redirects to a different host
//     than the provider's are refused outright.
//   - Provider policy: an identifying User-Agent on every request
//     and a process-wide minimum-interval limiter per provider
//     host (Nominatim's usage policy caps clients at 1 req/s; the
//     limiter reserves slots so concurrent calls cannot burst).
//     Results are cached (1h, bounded) — Nominatim policy asks
//     clients to cache instead of re-asking. The exception is a
//     shared-origin centre: those results bypass the cache so
//     nothing derived from consented coordinates outlives clear
//     or expiry (see locationService.search).
//   - Honest failure: a provider that is down, slow, or answering
//     garbage produces an execution error naming the provider;
//     an empty result set is reported as empty. Places are never
//     invented to fill a gap.
//   - Compact results: at most maxLocationResults places, fields
//     truncated, one line per place — a location answer costs a
//     few hundred tokens, and caps.go budgets each tool at 8 KiB.
//   - Results are third-party data: the tools are in
//     externalContentTools (result.go), so place names reach the
//     model delimited as untrusted, and ClassNetwork in the gate
//     (queries and coordinates leave the machine, so the owner
//     approves like web_search; plan mode still allows them as
//     read-only research, and the child gate denies them like
//     every network tool).
package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/irfan/orion/internal/egress"
	"github.com/irfan/orion/internal/model"
	"github.com/irfan/orion/internal/origin"
	"github.com/irfan/orion/internal/permissions"
)

// The factories for this file's tools (framework auto-discovery):
// each tool self-registers here, so adding a tool is one file. All
// five share the process-wide cache and rate limiters (see
// sharedLocationService); each factory builds its own provider so
// the registry's trusted egress CIDRs are honoured.
func init() {
	RegisterFactory("geocode", func(deps ToolDeps) (Tool, error) {
		svc, err := sharedLocationService(deps.TrustedEgressCIDRs, deps.TrustedProxies)
		if err != nil {
			return nil, err
		}
		return &geocodeTool{svc: svc}, nil
	})
	RegisterFactory("place_search", func(deps ToolDeps) (Tool, error) {
		svc, err := sharedLocationService(deps.TrustedEgressCIDRs, deps.TrustedProxies)
		if err != nil {
			return nil, err
		}
		return &placeSearchTool{svc: svc}, nil
	})
	RegisterFactory("reverse_geocode", func(deps ToolDeps) (Tool, error) {
		svc, err := sharedLocationService(deps.TrustedEgressCIDRs, deps.TrustedProxies)
		if err != nil {
			return nil, err
		}
		return &reverseGeocodeTool{svc: svc}, nil
	})
	RegisterFactory("place_nearby", func(deps ToolDeps) (Tool, error) {
		svc, err := sharedLocationService(deps.TrustedEgressCIDRs, deps.TrustedProxies)
		if err != nil {
			return nil, err
		}
		return &placeNearbyTool{svc: svc}, nil
	})
	RegisterFactory("route", func(deps ToolDeps) (Tool, error) {
		svc, err := sharedLocationService(deps.TrustedEgressCIDRs, deps.TrustedProxies)
		if err != nil {
			return nil, err
		}
		return &routeTool{svc: svc}, nil
	})
}

const (
	// locationUserAgent identifies Orion to the OSM services, as
	// the Nominatim usage policy requires (a stock library UA is
	// grounds for blocking). It carries no personal data.
	locationUserAgent = "Orion/0.1 (personal agent; https://github.com/irfan420x/orion-agent)"

	// Fixed provider bases. These are the ONLY hosts the location
	// tools ever contact; nothing user-supplied can change them.
	nominatimBaseURL = "https://nominatim.openstreetmap.org"
	overpassBaseURL  = "https://overpass-api.de/api"
	// The main public Overpass instance regularly 502s/times
	// out under load (seen live 2026-12-15; the kumi.systems
	// mirror was broken server-side the same day). NearbyPlaces
	// therefore falls back to a bounded Nominatim category
	// search — same OSM data, honest note in the result —
	// instead of dying with Overpass.
	osrmBaseURL = "https://routing.openstreetmap.de"

	defaultLocationResults = 5
	maxLocationResults     = 10
	// maxLocationTextRunes bounds a query/address/place-name
	// argument: real addresses fit easily, absurd input is refused
	// before it reaches a provider.
	maxLocationTextRunes = 200
	// locationBodyCap bounds one provider response body. Nominatim
	// and OSRM answers are kilobytes; Overpass around-queries are
	// capped by element count in the QL, so 1 MiB is generous.
	locationBodyCap = 1 << 20
	// locationCacheTTL: places and routes change slowly, and the
	// Nominatim policy explicitly asks clients to cache. One hour
	// keeps answers fresh enough for "nearby mosque" while making
	// repeat questions free.
	locationCacheTTL = time.Hour
	// locationNegativeCacheTTL bounds how long an honest empty /
	// not-found / no-route answer is cached: long enough to stop
	// repeat asks hammering a free provider, short enough that a
	// transient empty answer (or a newly mapped place) is not
	// frozen for the full hour.
	locationNegativeCacheTTL = 5 * time.Minute
	locationCacheMax         = 512
	// Candidate caps: Overpass QL "out center tags N" and the
	// Nominatim fallback limit. Hitting either means the list may
	// be incomplete, which the result note must say (P2-1).
	overpassCandidateCap   = 100
	fallbackCandidateLimit = 20
	locationAttribution    = "Source: OpenStreetMap contributors (ODbL)."
)

// coords is a validated latitude/longitude pair.
type coords struct {
	Lat float64
	Lon float64
}

func (c coords) valid() bool {
	return !math.IsNaN(c.Lat) && !math.IsNaN(c.Lon) &&
		!math.IsInf(c.Lat, 0) && !math.IsInf(c.Lon, 0) &&
		c.Lat >= -90 && c.Lat <= 90 && c.Lon >= -180 && c.Lon <= 180
}

func (c coords) String() string {
	return fmt.Sprintf("%.5f, %.5f", c.Lat, c.Lon)
}

// place is one provider-neutral location result. A Google-backed
// provider fills the same shape; fields a provider cannot supply
// stay empty rather than being guessed.
type place struct {
	Name     string
	Address  string
	Category string
	Coords   coords
	// DistanceM is the straight-line distance from the search
	// centre in metres; negative means "no centre, unknown".
	DistanceM float64
}

// locationProvider is the backend seam. Implementations must
// honour ctx, must never fabricate results on failure (return an
// error instead), and must bound their own output.
type locationProvider interface {
	// Name identifies the backend for result headers and errors,
	// e.g. "OpenStreetMap".
	Name() string
	// Geocode resolves an address or place name to candidate
	// places, best first, at most limit of them.
	Geocode(ctx context.Context, address string, limit int) (places []place, note string, err error)
	// SearchPlaces finds places matching a name/query, biased
	// toward near when set. Provider relevance order is kept;
	// distances are the service's job. note labels a query
	// variant retry ("" normally), like NearbyPlaces.
	SearchPlaces(ctx context.Context, query string, near *coords, limit int) (places []place, note string, err error)
	// ReverseGeocode resolves coordinates to the nearest known
	// place/address. found=false means the provider answered
	// honestly that nothing is there (open water, empty land).
	ReverseGeocode(ctx context.Context, c coords) (pl place, found bool, err error)
	// NearbyPlaces finds places of one canonical category (see
	// locationCategories) around a centre. The provider returns
	// candidates; radius filtering, distance sorting and the
	// limit are the service's job. note is a short honesty label
	// when a fallback path served the answer ("" normally).
	NearbyPlaces(ctx context.Context, category string, centre coords, radiusM int) (places []place, note string, err error)
	// Route computes directions between two points for a mode
	// (walk, drive or bike). Found=false is the provider's
	// honest "no route exists", not a failure.
	Route(ctx context.Context, from, to coords, mode string) (routeResult, error)
}

// routeStep is one compact direction step.
type routeStep struct {
	Instruction string
	DistanceM   float64
}

// routeResult is one provider-neutral route.
type routeResult struct {
	Found     bool
	DistanceM float64
	DurationS float64
	Steps     []routeStep
}

// locationService is the tools' shared front door: cache in front
// of the provider, so repeat questions never re-hit a free
// provider. The cache and the provider's rate limiters are
// process-wide (sharedLocationService); tests build their own.
type locationService struct {
	provider locationProvider
	cache    *locationCache
}

type placesCacheHit struct {
	places []place
	note   string
}

// geocode resolves an address/place name, cached — except when
// shared=true (a manual place-name origin's label): that result
// is derived from the owner's consented origin and, like shared
// search/nearby/route, must not be retained in the process cache
// past clear/expiry, so it bypasses the cache entirely.
func (s *locationService) geocode(ctx context.Context, address string, limit int, shared bool) ([]place, string, error) {
	key := "geocode|" + foldLocationKey(address) + "|" + strconv.Itoa(limit)
	if !shared {
		if v, ok := s.cache.get(key); ok {
			hit := v.(placesCacheHit)
			return hit.places, hit.note, nil
		}
	}
	places, note, err := s.provider.Geocode(ctx, address, limit)
	if err != nil {
		return nil, "", err
	}
	places = truncatePlaces(places, limit)
	if !shared {
		s.cache.setTTL(key, placesCacheHit{places: places, note: note}, placesTTL(places))
	}
	return places, note, nil
}

// truncatePlaces enforces the limit service-side: a provider
// over-returning must not widen the rendered/cached answer.
func truncatePlaces(places []place, limit int) []place {
	if len(places) > limit {
		return places[:limit]
	}
	return places
}

// placesTTL: empty answers are negative results, cached briefly.
func placesTTL(places []place) time.Duration {
	if len(places) == 0 {
		return locationNegativeCacheTTL
	}
	return locationCacheTTL
}

// search caches by query+centre — except when the centre is the
// owner's consented shared origin (shared=true): a result derived
// from shared coordinates must not be retained in the process
// cache past clear/expiry, so shared searches bypass the cache
// entirely (no read, no write). The same rule applies to nearby
// and route below.
func (s *locationService) search(ctx context.Context, query string, near *coords, limit int, shared bool) ([]place, string, error) {
	key := "search|" + foldLocationKey(query) + "|" + strconv.Itoa(limit)
	if near != nil {
		key += fmt.Sprintf("|%.5f,%.5f", near.Lat, near.Lon) // exact centre: cached distances stay true
	}
	if !shared {
		if v, ok := s.cache.get(key); ok {
			hit := v.(placesCacheHit)
			return hit.places, hit.note, nil
		}
	}
	places, note, err := s.provider.SearchPlaces(ctx, query, near, limit)
	if err != nil {
		return nil, "", err
	}
	places = truncatePlaces(places, limit)
	if near != nil {
		for i := range places {
			places[i].DistanceM = haversineM(*near, places[i].Coords)
		}
	}
	if !shared {
		s.cache.setTTL(key, placesCacheHit{places: places, note: note}, placesTTL(places))
	}
	return places, note, nil
}

func (s *locationService) reverseGeocode(ctx context.Context, c coords) (place, bool, error) {
	key := fmt.Sprintf("reverse|%.5f,%.5f", c.Lat, c.Lon)
	if v, ok := s.cache.get(key); ok {
		hit := v.(reverseCacheHit)
		return hit.place, hit.found, nil
	}
	pl, found, err := s.provider.ReverseGeocode(ctx, c)
	if err != nil {
		return place{}, false, err
	}
	ttl := locationCacheTTL
	if !found {
		ttl = locationNegativeCacheTTL
	}
	s.cache.setTTL(key, reverseCacheHit{place: pl, found: found}, ttl)
	return pl, found, nil
}

type nearbyCacheHit struct {
	places []place
	note   string
}

func (s *locationService) nearby(ctx context.Context, category string, centre coords, radiusM, limit int, shared bool) ([]place, string, error) {
	key := fmt.Sprintf("nearby|%s|%.5f,%.5f|%d|%d", category, centre.Lat, centre.Lon, radiusM, limit)
	if v, ok := s.cache.get(key); ok && !shared {
		hit := v.(nearbyCacheHit)
		return hit.places, hit.note, nil
	}
	places, note, err := s.provider.NearbyPlaces(ctx, category, centre, radiusM)
	if err != nil {
		return nil, "", err
	}
	kept := places[:0]
	for _, pl := range places {
		pl.DistanceM = haversineM(centre, pl.Coords)
		if pl.DistanceM <= float64(radiusM) {
			kept = append(kept, pl)
		}
	}
	kept = sortPlacesByDistance(kept, limit)
	if !shared {
		s.cache.setTTL(key, nearbyCacheHit{places: kept, note: note}, placesTTL(kept))
	}
	return kept, note, nil
}

func (s *locationService) route(ctx context.Context, from, to coords, mode string, shared bool) (routeResult, error) {
	key := fmt.Sprintf("route|%s|%.5f,%.5f|%.5f,%.5f", mode, from.Lat, from.Lon, to.Lat, to.Lon)
	if v, ok := s.cache.get(key); ok && !shared {
		return v.(routeResult), nil
	}
	res, err := s.provider.Route(ctx, from, to, mode)
	if err != nil {
		return routeResult{}, err
	}
	if !shared {
		ttl := locationCacheTTL
		if !res.Found {
			ttl = locationNegativeCacheTTL
		}
		s.cache.setTTL(key, res, ttl)
	}
	return res, nil
}

// resolveEndpoint turns a route endpoint argument into
// coordinates: "shared" is the owner's consented origin (its
// description, never coordinates, becomes the display name), a
// "lat,lon" literal is used directly, anything else is geocoded
// (cached). Not-found is an honest error naming the endpoint.
func (s *locationService) resolveEndpoint(ctx context.Context, tool, field, raw string) (coords, string, bool, error) {
	text, err := validateLocationText(tool, field, raw)
	if err != nil {
		return coords{}, "", false, err
	}
	if strings.EqualFold(text, "shared") {
		c, label, err := s.sharedOriginCoords(ctx, tool)
		return c, label, true, err
	}
	if c, ok := parseCoordsLiteral(text); ok {
		return c, text, false, nil
	}
	places, _, err := s.geocode(ctx, text, 1, false)
	if err != nil {
		return coords{}, "", false, locationToolError(tool, ctx, err)
	}
	if len(places) == 0 {
		return coords{}, "", false, &ToolError{Tool: tool, Kind: "execution", Err: fmt.Errorf("%s place %q was not found, so no route can be computed; ask for a fuller place name — do not invent a location", field, text)}
	}
	return places[0].Coords, places[0].Name, false, nil
}

// parseCoordsLiteral parses a "lat,lon" endpoint literal. Both
// halves must be plain numbers in range; anything else is a place
// name for the geocoder.
func parseCoordsLiteral(s string) (coords, bool) {
	parts := strings.Split(s, ",")
	if len(parts) != 2 {
		return coords{}, false
	}
	lat, err1 := strconv.ParseFloat(strings.TrimSpace(parts[0]), 64)
	lon, err2 := strconv.ParseFloat(strings.TrimSpace(parts[1]), 64)
	if err1 != nil || err2 != nil {
		return coords{}, false
	}
	c := coords{Lat: lat, Lon: lon}
	return c, c.valid()
}

type reverseCacheHit struct {
	place place
	found bool
}

// foldLocationKey normalises a cache-key text fragment: case and
// whitespace differences are the same question.
func foldLocationKey(s string) string {
	return strings.Join(strings.Fields(strings.ToLower(s)), " ")
}

// ---------------------------------------------------------------- cache

type locationCacheEntry struct {
	value   any
	expires time.Time
}

// locationCache is a bounded TTL cache. Eviction is oldest-first;
// the bound keeps a long-running daemon from accumulating entries
// forever. Safe for concurrent use.
type locationCache struct {
	mu    sync.Mutex
	m     map[string]locationCacheEntry
	order []string
	now   func() time.Time
}

func newLocationCache() *locationCache {
	return &locationCache{m: map[string]locationCacheEntry{}, now: time.Now}
}

func (c *locationCache) get(key string) (any, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.m[key]
	if !ok {
		return nil, false
	}
	if c.now().After(e.expires) {
		delete(c.m, key)
		c.removeFromOrder(key)
		return nil, false
	}
	return e.value, true
}

func (c *locationCache) set(key string, value any) {
	c.setTTL(key, value, locationCacheTTL)
}

func (c *locationCache) setTTL(key string, value any, ttl time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	// Re-set refreshes eviction order without duplicating the
	// order entry; stale duplicates would evict live entries.
	c.removeFromOrder(key)
	c.order = append(c.order, key)
	c.m[key] = locationCacheEntry{value: value, expires: c.now().Add(ttl)}
	for len(c.m) > locationCacheMax && len(c.order) > 0 {
		oldest := c.order[0]
		c.order = c.order[1:]
		delete(c.m, oldest)
	}
}

// removeFromOrder drops key from the eviction order. Caller holds mu.
func (c *locationCache) removeFromOrder(key string) {
	for i, k := range c.order {
		if k == key {
			c.order = append(c.order[:i], c.order[i+1:]...)
			return
		}
	}
}

// ---------------------------------------------------------------- limiter

// minIntervalLimiter spaces provider requests at least interval
// apart, process-wide. wait reserves the caller's slot under the
// mutex (so concurrent callers queue at successive slots instead
// of bursting together when the interval elapses), then sleeps
// until the slot, honouring ctx cancellation — a cancelled caller
// leaves its slot empty rather than shifting everyone else, which
// only ever makes the spacing wider.
type minIntervalLimiter struct {
	mu       sync.Mutex
	interval time.Duration
	next     time.Time
	now      func() time.Time
}

func newMinIntervalLimiter(interval time.Duration) *minIntervalLimiter {
	return &minIntervalLimiter{interval: interval, now: time.Now}
}

func (l *minIntervalLimiter) wait(ctx context.Context) error {
	if l == nil || l.interval <= 0 {
		return ctx.Err()
	}
	l.mu.Lock()
	now := l.now()
	slot := now
	if l.next.After(now) {
		slot = l.next
	}
	l.next = slot.Add(l.interval)
	l.mu.Unlock()
	delay := time.Until(slot)
	if delay <= 0 {
		return ctx.Err()
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// Process-wide limiter + cache singletons: the Nominatim 1 req/s
// policy binds the whole process (parent and child registries
// alike), and a cache split per registry would re-ask the same
// question. Providers are still built per registry so each
// registry's trusted egress CIDRs apply to its own requests.
var (
	sharedLocationCache    = newLocationCache()
	sharedLocationLimiters = map[string]*minIntervalLimiter{
		// Nominatim usage policy: absolute maximum 1 request per
		// second. 1.1s leaves margin for clock granularity.
		"nominatim": newMinIntervalLimiter(1100 * time.Millisecond),
		// Overpass and the OSM.de OSRM instances are free fair-use
		// services; 1s spacing keeps Orion a polite client.
		"overpass": newMinIntervalLimiter(time.Second),
		"osrm":     newMinIntervalLimiter(time.Second),
		// Open-Meteo (weather tool) is a free fair-use service;
		// 1s spacing, same politeness bound.
		"open-meteo": newMinIntervalLimiter(time.Second),
	}
)

// sharedLocationService builds a service on the production OSM
// provider with the process-wide cache and limiters.
func sharedLocationService(trustedCIDRs, trustedProxies []string) (*locationService, error) {
	nets, err := parseTrustedEgressCIDRs(trustedCIDRs)
	if err != nil {
		return nil, err
	}
	proxies, err := parseTrustedProxies(trustedProxies)
	if err != nil {
		return nil, err
	}
	return &locationService{
		provider: &osmProvider{
			nominatimBase:  nominatimBaseURL,
			overpassBases:  []string{overpassBaseURL},
			osrmBase:       osrmBaseURL,
			trusted:        nets,
			trustedProxies: proxies,
			limiters:       sharedLocationLimiters,
		},
		cache: sharedLocationCache,
	}, nil
}

// ---------------------------------------------------------------- OSM provider

// osmProvider is the OpenStreetMap backend: Nominatim, Overpass
// and OSRM over fixed hosts. The base fields exist so tests can
// point the provider at a recorded-fixture server; production
// always uses the constants above (sharedLocationService).
type osmProvider struct {
	nominatimBase string
	overpassBases []string
	osrmBase      string
	trusted       []*net.IPNet
	// trustedProxies: see webFetchTool.trustedProxies (F-23);
	// location shares the fetchSession proxy guard.
	trustedProxies []egress.TrustedProxy
	limiters       map[string]*minIntervalLimiter
}

func (p *osmProvider) Name() string { return "OpenStreetMap" }

// errLocationProvider marks a provider-side failure (down, slow,
// non-2xx, malformed answer): the tool layer renders it as an
// honest execution error, never as an empty or invented result.
var errLocationProvider = errors.New("location provider unavailable")

// stripProviderError removes any *url.Error wrapper from a
// provider transport error. url.Error's text embeds the full
// request URL — and location URLs carry coordinates in the query
// (lat/lon, viewbox) or path (OSRM endpoints), so rendering it
// with %v would leak the owner's shared coordinates into the
// tool result, history and journal. Only the inner transport
// cause (dial/TLS/timeout, provider host at most) survives.
func stripProviderError(err error) error {
	for {
		var urlErr *url.Error
		if !errors.As(err, &urlErr) || urlErr.Err == nil {
			return err
		}
		err = urlErr.Err
	}
}

// providerErrorText renders provider-controlled error text
// (Overpass remark, OSRM code/message) and providerFieldText
// renders provider-controlled result fields (place name/address/
// category, OSRM step name/maneuver): both bounded, bracket-
// stripped and with coordinate-like decimals redacted. A provider
// echoing the query must not bounce the shared centre — or a
// forged "[location: ...]" note — back into the result, history
// or journal. Every provider string that reaches a result or an
// error goes through one of these; none renders verbatim.
var coordLikeDecimal = regexp.MustCompile(`-?\d+\.\d{3,}`)

// locationBrackets are the bracket runes stripped from provider
// and label text: ASCII plus the fullwidth/ideographic forms a
// forged note could hide behind.
const locationBrackets = "[]【】［］〔〕〈〉《》「」『』"

func providerText(text string, maxRunes int) string {
	text = strings.Map(func(r rune) rune {
		if strings.ContainsRune(locationBrackets, r) {
			return ' '
		}
		return r
	}, text)
	return coordLikeDecimal.ReplaceAllString(truncateLocationField(text, maxRunes), "[redacted]")
}

func providerErrorText(text string, maxRunes int) string {
	return providerText(text, maxRunes)
}

func providerFieldText(text string, maxRunes int) string {
	return providerText(text, maxRunes)
}

// doJSON performs one provider request and returns the body. The
// URL must already be built from a fixed provider base; doJSON
// re-checks the scheme and refuses redirects off the provider
// host, routes through the fetchSession SSRF guard (pinned dial,
// trusted egress), spaces the request through the host's limiter,
// and caps the body. label names the service for errors
// ("Nominatim", "Overpass", "OSRM").
func (p *osmProvider) doJSON(ctx context.Context, limiterKey, label, method, rawURL string, form url.Values, timeout time.Duration) ([]byte, error) {
	parsed, err := url.Parse(rawURL)
	if err != nil || parsed.Host == "" || (parsed.Scheme != "https" && parsed.Scheme != "http") {
		return nil, fmt.Errorf("%w: %s request URL is malformed", errLocationProvider, label)
	}
	reqCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	session := newFetchSessionWithProxies(p.trusted, p.trustedProxies)
	if err := session.resolveHost(reqCtx, parsed.Host); err != nil {
		if errors.Is(err, errNonPublicAddress) {
			return nil, fmt.Errorf("%w: %s host refused by the SSRF guard: %v", errLocationProvider, label, stripProviderError(err))
		}
		return nil, fmt.Errorf("%w: cannot reach %s: %v", errLocationProvider, label, stripProviderError(err))
	}
	var body io.Reader
	if form != nil {
		body = strings.NewReader(form.Encode())
	}
	req, err := http.NewRequestWithContext(reqCtx, method, rawURL, body)
	if err != nil {
		return nil, fmt.Errorf("%w: %s request: %v", errLocationProvider, label, stripProviderError(err))
	}
	req.Header.Set("User-Agent", locationUserAgent)
	req.Header.Set("Accept", "application/json")
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	client := session.newClient()
	// Fixed-host rule, redirect edition: the SSRF guard already
	// re-validates every hop, but a provider redirecting Orion to
	// a third host is refused outright — the location tools only
	// ever talk to their provider hosts.
	providerHost := parsed.Host
	client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= 3 {
			return fmt.Errorf("too many redirects (max 3)")
		}
		if !strings.EqualFold(req.URL.Host, providerHost) {
			return fmt.Errorf("refusing redirect from %s to a different host %q", providerHost, providerErrorText(req.URL.Host, 80))
		}
		if req.URL.Scheme != parsed.Scheme {
			// Scheme pin: production bases are https, so a
			// redirect may never downgrade (or otherwise change)
			// the scheme, even on the provider host itself.
			return fmt.Errorf("refusing redirect from %s scheme %q to scheme %q", providerHost, parsed.Scheme, providerErrorText(req.URL.Scheme, 20))
		}
		return session.resolveHost(req.Context(), req.URL.Host)
	}
	defer client.CloseIdleConnections()
	// Limiter wait last, immediately before the request leaves:
	// spacing must measure provider hits, not local setup/DNS.
	if err := p.limiters[limiterKey].wait(ctx); err != nil {
		return nil, err
	}
	resp, err := client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("%w: %s request failed: %v", errLocationProvider, label, stripProviderError(err))
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, locationBodyCap+1))
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("%w: reading %s response: %v", errLocationProvider, label, stripProviderError(err))
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("%w: %s returned status %d", errLocationProvider, label, resp.StatusCode)
	}
	if len(data) > locationBodyCap {
		return nil, fmt.Errorf("%w: %s response over %d bytes", errLocationProvider, label, locationBodyCap)
	}
	return data, nil
}

// nominatimPlace is one Nominatim jsonv2 result. Lat/Lon arrive
// as strings; they are parsed and range-checked, never trusted.
type nominatimPlace struct {
	Name        string            `json:"name"`
	DisplayName string            `json:"display_name"`
	Lat         string            `json:"lat"`
	Lon         string            `json:"lon"`
	Class       string            `json:"class"`
	Type        string            `json:"type"`
	Extratags   map[string]string `json:"extratags"`
	Address     map[string]string `json:"address"`
}

func (n nominatimPlace) toPlace() (place, bool) {
	lat, err1 := strconv.ParseFloat(n.Lat, 64)
	lon, err2 := strconv.ParseFloat(n.Lon, 64)
	c := coords{Lat: lat, Lon: lon}
	if err1 != nil || err2 != nil || !c.valid() {
		return place{}, false
	}
	name := strings.TrimSpace(n.Name)
	address := strings.TrimSpace(n.DisplayName)
	if name == "" {
		// display_name's first segment is the best name available.
		name = address
		if i := strings.Index(address, ","); i > 0 {
			name = strings.TrimSpace(address[:i])
		}
	} else if strings.HasPrefix(address, name+",") {
		address = strings.TrimSpace(strings.TrimPrefix(address, name+","))
	}
	if name == "" {
		return place{}, false
	}
	category := strings.ReplaceAll(n.Type, "_", " ")
	if n.Class != "" && n.Class != n.Type {
		category = strings.ReplaceAll(n.Class, "_", " ") + ": " + category
	}
	return place{
		Name:      providerFieldText(name, 120),
		Address:   providerFieldText(address, 200),
		Category:  providerFieldText(category, 60),
		Coords:    c,
		DistanceM: -1,
	}, true
}

// nominatimSearch runs one Nominatim /search query. near, when
// set, biases ranking with a viewbox around the centre (bounded=0:
// a bias, never a hard filter that could hide the real answer).
func (p *osmProvider) nominatimSearch(ctx context.Context, query string, near *coords, limit int) ([]place, error) {
	q := url.Values{
		"q":              {query},
		"format":         {"jsonv2"},
		"addressdetails": {"1"},
		"limit":          {strconv.Itoa(limit)},
	}
	if near != nil {
		const span = 0.09 // ~10 km half-box at the equator
		q.Set("viewbox", fmt.Sprintf("%f,%f,%f,%f",
			near.Lon-span, near.Lat+span, near.Lon+span, near.Lat-span))
		q.Set("bounded", "0")
	}
	data, err := p.doJSON(ctx, "nominatim", "Nominatim", http.MethodGet,
		p.nominatimBase+"/search?"+q.Encode(), nil, 15*time.Second)
	if err != nil {
		return nil, err
	}
	var raw []nominatimPlace
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, fmt.Errorf("%w: cannot parse Nominatim response: %v", errLocationProvider, err)
	}
	places := make([]place, 0, len(raw))
	for _, n := range raw {
		if pl, ok := n.toPlace(); ok {
			places = append(places, pl)
		}
	}
	if len(raw) > 0 && len(places) == 0 {
		return nil, fmt.Errorf("%w: Nominatim returned only malformed places", errLocationProvider)
	}
	return places, nil
}

func (p *osmProvider) Geocode(ctx context.Context, address string, limit int) ([]place, string, error) {
	return p.nominatimSearchWithVariants(ctx, address, nil, limit)
}

func (p *osmProvider) SearchPlaces(ctx context.Context, query string, near *coords, limit int) ([]place, string, error) {
	return p.nominatimSearchWithVariants(ctx, query, near, limit)
}

// nominatimSearchWithVariants retries once with a query variant
// when the first search finds nothing: OSM names Singapore MRT/LRT
// stations without the "MRT" token ("Kaki Bukit", not "Kaki Bukit
// MRT" — verified live 2026-12-15), so the suffixed query every
// user naturally types returns empty. Dropping the standalone
// transit token is the one principled variant; anything else
// stays an honest empty result for the model to rephrase.
func (p *osmProvider) nominatimSearchWithVariants(ctx context.Context, query string, near *coords, limit int) ([]place, string, error) {
	places, err := p.nominatimSearch(ctx, query, near, limit)
	if err != nil || len(places) > 0 {
		return places, "", err
	}
	variant := dropTransitTokens(query)
	if variant == "" || variant == query {
		return places, "", nil
	}
	places, err = p.nominatimSearch(ctx, variant, near, limit)
	if err != nil {
		return nil, "", err
	}
	// Label the retry: the answer matched the variant, not the
	// query as asked, and the header must not pretend otherwise.
	return places, fmt.Sprintf("retried as %q (transit suffix dropped)", variant), nil
}

func dropTransitTokens(query string) string {
	fields := strings.Fields(query)
	kept := fields[:0]
	for _, f := range fields {
		if strings.EqualFold(f, "MRT") || strings.EqualFold(f, "LRT") {
			continue
		}
		kept = append(kept, f)
	}
	if len(kept) == 0 {
		return ""
	}
	return strings.Join(kept, " ")
}

func (p *osmProvider) ReverseGeocode(ctx context.Context, c coords) (place, bool, error) {
	q := url.Values{
		"lat":            {strconv.FormatFloat(c.Lat, 'f', -1, 64)},
		"lon":            {strconv.FormatFloat(c.Lon, 'f', -1, 64)},
		"format":         {"jsonv2"},
		"addressdetails": {"1"},
		"zoom":           {"18"},
	}
	data, err := p.doJSON(ctx, "nominatim", "Nominatim", http.MethodGet,
		p.nominatimBase+"/reverse?"+q.Encode(), nil, 15*time.Second)
	if err != nil {
		return place{}, false, err
	}
	// Nominatim answers {"error":"Unable to geocode"} for open
	// water / unmapped points: an honest not-found, not a failure.
	var probe struct {
		Error string `json:"error"`
	}
	if err := json.Unmarshal(data, &probe); err == nil && probe.Error != "" {
		return place{}, false, nil
	}
	var raw nominatimPlace
	if err := json.Unmarshal(data, &raw); err != nil {
		return place{}, false, fmt.Errorf("%w: cannot parse Nominatim reverse response: %v", errLocationProvider, err)
	}
	pl, ok := raw.toPlace()
	if !ok {
		return place{}, false, fmt.Errorf("%w: Nominatim reverse returned a malformed place", errLocationProvider)
	}
	// The answer describes the requested point; report the
	// requested coordinates, not the snapped feature's.
	pl.Coords = c
	return pl, true, nil
}

// ---------------------------------------------------------------- shared tool helpers

// validateLocationText checks a query/address/name argument:
// non-empty, bounded, no control characters (they have no place
// in a place name and would corrupt the rendered result lines).
func validateLocationText(tool, field, s string) (string, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return "", &ToolError{Tool: tool, Kind: "invalid_args", Err: fmt.Errorf("%s must not be empty", field)}
	}
	if utf8.RuneCountInString(s) > maxLocationTextRunes {
		return "", &ToolError{Tool: tool, Kind: "invalid_args", Err: fmt.Errorf("%s is over %d characters", field, maxLocationTextRunes)}
	}
	for _, r := range s {
		if unicode.IsControl(r) {
			return "", &ToolError{Tool: tool, Kind: "invalid_args", Err: fmt.Errorf("%s must not contain control characters", field)}
		}
	}
	return s, nil
}

// clampLocationLimit applies the result-count budget: default 5,
// hard cap 10 — a location answer is a short list, not a dump.
func clampLocationLimit(limit *int) int {
	if limit == nil {
		return defaultLocationResults
	}
	if *limit < 1 {
		return 1
	}
	if *limit > maxLocationResults {
		return maxLocationResults
	}
	return *limit
}

// locationToolError maps a service/provider failure to the tool
// error contract: context cancellation is a timeout, everything
// else is an execution failure whose text says plainly that no
// result exists — the model must report the failure, never fill
// the gap with an invented place.
func locationToolError(tool string, ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return &ToolError{Tool: tool, Kind: "timeout", Err: ctx.Err()}
	}
	return &ToolError{Tool: tool, Kind: "execution", Err: fmt.Errorf("%v — no location result; tell the user the lookup failed, do not invent places", err)}
}

// truncateLocationField bounds one rendered field rune-safely.
func truncateLocationField(s string, maxRunes int) string {
	s = strings.Join(strings.Fields(s), " ")
	if utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	return string([]rune(s)[:maxRunes]) + "…"
}

// haversineM is the straight-line distance between two points.
func haversineM(a, b coords) float64 {
	const earthR = 6371000.0
	lat1 := a.Lat * math.Pi / 180
	lat2 := b.Lat * math.Pi / 180
	dLat := (b.Lat - a.Lat) * math.Pi / 180
	dLon := (b.Lon - a.Lon) * math.Pi / 180
	h := math.Sin(dLat/2)*math.Sin(dLat/2) +
		math.Cos(lat1)*math.Cos(lat2)*math.Sin(dLon/2)*math.Sin(dLon/2)
	return 2 * earthR * math.Asin(math.Sqrt(h))
}

// formatDistanceM renders metres the way a person reads them.
func formatDistanceM(m float64) string {
	if m < 1000 {
		return fmt.Sprintf("%d m", int(math.Round(m/10)*10))
	}
	return fmt.Sprintf("%.1f km", m/1000)
}

// renderPlaces renders the compact one-line-per-place result.
// Distances appear only when the provider/service measured them
// (DistanceM >= 0).
func renderPlaces(header string, places []place) string {
	var b strings.Builder
	b.WriteString(header)
	for i, pl := range places {
		fmt.Fprintf(&b, "\n%d. %s", i+1, pl.Name)
		if pl.Category != "" {
			fmt.Fprintf(&b, " (%s)", pl.Category)
		}
		if pl.DistanceM >= 0 {
			fmt.Fprintf(&b, " — %s away", formatDistanceM(pl.DistanceM))
		}
		if pl.Address != "" {
			fmt.Fprintf(&b, " — %s", pl.Address)
		}
		fmt.Fprintf(&b, " [%s]", pl.Coords)
	}
	b.WriteString("\n" + locationAttribution)
	return b.String()
}

// sortPlacesByDistance orders nearest-first and drops anything
// past limit. Places without a measured distance keep their
// provider order after the measured ones.
func sortPlacesByDistance(places []place, limit int) []place {
	sort.SliceStable(places, func(i, j int) bool {
		di, dj := places[i].DistanceM, places[j].DistanceM
		if di < 0 || dj < 0 {
			return di >= 0 && dj < 0
		}
		return di < dj
	})
	if len(places) > limit {
		places = places[:limit]
	}
	return places
}

// ---------------------------------------------------------------- geocode

type geocodeTool struct {
	svc *locationService
}

func (t *geocodeTool) Name() string { return "geocode" }

// RiskClass declares the tool network: the address leaves the
// machine to the location provider, like web_search's query.
func (t *geocodeTool) RiskClass() permissions.Class { return permissions.ClassNetwork }

func (t *geocodeTool) Description() string {
	return "Resolve an address or place name to coordinates (OpenStreetMap). Returns up to 10 candidate places with name, category, address and lat/lon. Use it to turn a name like \"CDC Ubi\" into coordinates for place_nearby or route, or to check where a place is. If it returns no results, web_search the official address and geocode that; if still nothing, say so — never invent coordinates."
}

func (t *geocodeTool) Definition() model.ToolDefinition {
	return model.ToolDefinition{
		Name:        t.Name(),
		Description: t.Description(),
		Parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"address": map[string]any{"type": "string", "description": "Address or place name, e.g. \"CDC Ubi Singapore\". Required."},
				"limit":   map[string]any{"type": "integer", "description": "Maximum candidates. Default 5, max 10."},
			},
			"required": []string{"address"},
		},
	}
}

type geocodeArgs struct {
	Address string `json:"address"`
	Limit   *int   `json:"limit,omitempty"`
}

func (t *geocodeTool) Execute(ctx context.Context, args json.RawMessage) (string, error) {
	var a geocodeArgs
	if err := decodeArgs(t.Name(), args, &a); err != nil {
		return "", err
	}
	address, err := validateLocationText(t.Name(), "address", a.Address)
	if err != nil {
		return "", err
	}
	limit := clampLocationLimit(a.Limit)
	places, note, err := t.svc.geocode(ctx, address, limit, false)
	if err != nil {
		return "", locationToolError(t.Name(), ctx, err)
	}
	if note != "" {
		note = " [" + note + "]"
	}
	if len(places) == 0 {
		return fmt.Sprintf("geocode via %s%s: no results for %q. The provider found nothing — try a fuller address (area + city/country) or tell the user it was not found. Do not invent coordinates.\n%s",
			t.svc.provider.Name(), note, address, locationAttribution), nil
	}
	return renderPlaces(fmt.Sprintf("geocode via %s%s: %d result(s) for %q",
		t.svc.provider.Name(), note, len(places), address), places), nil
}

// consentFlowInstruction is the refusal text when a query needs
// the user's location and no live consent rides the turn: ask
// them to share through the surface's native flow, or name a
// place — then still answer. Never guess a centre.
const consentFlowInstruction = "ask the user to share their location (Telegram: /location or the attachment menu; control UI: the share-location button; CLI: /location <place>) or to name a place/area instead, then retry with origin:\"shared\" or near:<place name> — do not invent coordinates"

// resolveCentre turns the optional centre arguments shared by
// place_search and place_nearby into coordinates. The contract is
// explicit — exactly one centre source per call:
//
//   - origin:\"shared\": the owner's consented origin injected into
//     the turn context by the surface adapter (internal/origin).
//     Coordinates never travel in tool args or headers; the
//     returned shared=true makes centreLabel print the origin's
//     description only. No live consent is an honest refusal
//     carrying the ask-share-or-name-a-place flow.
//   - lat+lon the model was explicitly given, or
//   - near: a place name, geocoded (cached).
//
// Mixing sources is invalid_args, not silent precedence. With no
// source: nil when required is false, else the consent refusal.
// The returned name is the resolved centre's display name ("" for
// explicit lat/lon), so headers can say "within 3.0 km of CDC Ubi
// [coords]" — or, for a shared origin, "of your shared location"
// with no coordinates at all.
func (s *locationService) resolveCentre(ctx context.Context, tool, near, originArg string, lat, lon *float64, required bool) (centre *coords, name string, shared bool, err error) {
	if (lat == nil) != (lon == nil) {
		return nil, "", false, &ToolError{Tool: tool, Kind: "invalid_args", Err: fmt.Errorf("lat and lon must be given together")}
	}
	sources := 0
	if lat != nil {
		sources++
	}
	if strings.TrimSpace(near) != "" {
		sources++
	}
	if strings.TrimSpace(originArg) != "" {
		sources++
	}
	if sources > 1 {
		return nil, "", false, &ToolError{Tool: tool, Kind: "invalid_args", Err: fmt.Errorf("give exactly one centre: origin:\"shared\", near, or lat+lon — not a combination")}
	}
	if strings.TrimSpace(originArg) != "" {
		if !strings.EqualFold(strings.TrimSpace(originArg), "shared") {
			return nil, "", false, &ToolError{Tool: tool, Kind: "invalid_args", Err: fmt.Errorf("origin must be \"shared\" (the user's consented location); use near for a place name or lat+lon for explicit coordinates")}
		}
		c, label, err := s.sharedOriginCoords(ctx, tool)
		if err != nil {
			return nil, "", false, err
		}
		return &c, label, true, nil
	}
	if lat != nil {
		c := coords{Lat: *lat, Lon: *lon}
		if !c.valid() {
			return nil, "", false, &ToolError{Tool: tool, Kind: "invalid_args", Err: fmt.Errorf("lat/lon out of range: lat must be -90..90 and lon -180..180")}
		}
		return &c, "", false, nil
	}
	if strings.TrimSpace(near) != "" {
		c, placeName, err := s.geocodeCentre(ctx, tool, near, false)
		if err != nil {
			return nil, "", false, err
		}
		return &c, placeName, false, nil
	}
	if required {
		return nil, "", false, &ToolError{Tool: tool, Kind: "invalid_args", Err: fmt.Errorf("a centre is required and the user's location is unknown: %s", consentFlowInstruction)}
	}
	return nil, "", false, nil
}

// geocodeCentre resolves a place name to centre coordinates plus
// the resolved place's display name. shared=true (a manual
// origin's label) bypasses the geocode cache; see geocode.
func (s *locationService) geocodeCentre(ctx context.Context, tool, near string, shared bool) (coords, string, error) {
	name, err := validateLocationText(tool, "near", near)
	if err != nil {
		return coords{}, "", err
	}
	places, _, err := s.geocode(ctx, name, 1, shared)
	if err != nil {
		return coords{}, "", locationToolError(tool, ctx, err)
	}
	if len(places) == 0 {
		return coords{}, "", &ToolError{Tool: tool, Kind: "execution", Err: fmt.Errorf("near place %q was not found, so no search centre exists; ask for a fuller place name — do not invent a location", name)}
	}
	return places[0].Coords, places[0].Name, nil
}

// sharedOriginCoords resolves the turn's consented origin to
// coordinates plus its coordinate-free description. A manual
// place-name origin geocodes its label for this query; a coords
// origin is used as shared. No live consent refuses with the
// consent flow — the tool never falls back to a guessed centre.
func (s *locationService) sharedOriginCoords(ctx context.Context, tool string) (coords, string, error) {
	o, ok := origin.FromContext(ctx)
	if !ok {
		return coords{}, "", &ToolError{Tool: tool, Kind: "invalid_args", Err: fmt.Errorf("no shared location is available for this turn (not shared, declined, or expired): %s", consentFlowInstruction)}
	}
	if o.HasCoords {
		return coords{Lat: o.Lat, Lon: o.Lon}, o.Describe(), nil
	}
	c, _, err := s.geocodeCentre(ctx, tool, o.Label, true)
	if err != nil {
		return coords{}, "", err
	}
	return c, o.Describe(), nil
}

// centreLabel renders a centre for headers: "Name [coords]" for a
// resolved place name, bare coords for explicit lat/lon, and for
// a shared origin the description alone — the owner's coordinates
// never enter a result header, history or log.
func centreLabel(centre *coords, name string, shared bool) string {
	if shared {
		return name
	}
	if name != "" {
		return fmt.Sprintf("%s [%s]", name, centre)
	}
	return centre.String()
}

// ---------------------------------------------------------------- place_search

type placeSearchTool struct {
	svc *locationService
}

func (t *placeSearchTool) Name() string { return "place_search" }

// RiskClass declares the tool network: the query (and any centre
// coordinates) leave the machine to the location provider.
func (t *placeSearchTool) RiskClass() permissions.Class { return permissions.ClassNetwork }

func (t *placeSearchTool) Description() string {
	return "Search for a named place or business (OpenStreetMap), optionally near a location. Give query plus origin:\"shared\" (the user's shared location), near (a place/area name) or lat+lon to bias results and get distances. Returns name, category, distance, address and coordinates per result. For \"what is near me\" by kind (mosque, ATM, food) use place_nearby instead. If it returns no results or fails, say so — never invent places."
}

func (t *placeSearchTool) Definition() model.ToolDefinition {
	return model.ToolDefinition{
		Name:        t.Name(),
		Description: t.Description(),
		Parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"query":  map[string]any{"type": "string", "description": "Place name or search query, e.g. \"Masjid Darul Ghufran\" or \"CDC Ubi\". Required."},
				"origin": map[string]any{"type": "string", "description": "Optional: \"shared\" = the user's consented shared location (only when they shared it this turn). Exactly one of origin/near/lat+lon."},
				"near":   map[string]any{"type": "string", "description": "Optional area/place name to search near, e.g. \"Kaki Bukit Singapore\"."},
				"lat":    map[string]any{"type": "number", "description": "Optional centre latitude (with lon)."},
				"lon":    map[string]any{"type": "number", "description": "Optional centre longitude (with lat)."},
				"limit":  map[string]any{"type": "integer", "description": "Maximum results. Default 5, max 10."},
			},
			"required": []string{"query"},
		},
	}
}

type placeSearchArgs struct {
	Query  string   `json:"query"`
	Origin string   `json:"origin,omitempty"`
	Near   string   `json:"near,omitempty"`
	Lat    *float64 `json:"lat,omitempty"`
	Lon    *float64 `json:"lon,omitempty"`
	Limit  *int     `json:"limit,omitempty"`
}

func (t *placeSearchTool) Execute(ctx context.Context, args json.RawMessage) (string, error) {
	var a placeSearchArgs
	if err := decodeArgs(t.Name(), args, &a); err != nil {
		return "", err
	}
	query, err := validateLocationText(t.Name(), "query", a.Query)
	if err != nil {
		return "", err
	}
	centre, centreName, shared, err := t.svc.resolveCentre(ctx, t.Name(), a.Near, a.Origin, a.Lat, a.Lon, false)
	if err != nil {
		return "", err
	}
	places, note, err := t.svc.search(ctx, query, centre, clampLocationLimit(a.Limit), shared)
	if err != nil {
		return "", locationToolError(t.Name(), ctx, err)
	}
	if note != "" {
		note = " [" + note + "]"
	}
	nearLabel := ""
	if centre != nil {
		nearLabel = " near " + centreLabel(centre, centreName, shared)
	}
	if len(places) == 0 {
		return fmt.Sprintf("place_search via %s%s: no results for %q%s. The provider found nothing — try a different spelling or a fuller query with area/city, or tell the user it was not found. Do not invent places.\n%s",
			t.svc.provider.Name(), note, query, nearLabel, locationAttribution), nil
	}
	return renderPlaces(fmt.Sprintf("place_search via %s%s: %d result(s) for %q%s",
		t.svc.provider.Name(), note, len(places), query, nearLabel), places), nil
}

// ---------------------------------------------------------------- reverse_geocode

type reverseGeocodeTool struct {
	svc *locationService
}

func (t *reverseGeocodeTool) Name() string { return "reverse_geocode" }

// RiskClass declares the tool network: the coordinates leave the
// machine to the location provider.
func (t *reverseGeocodeTool) RiskClass() permissions.Class { return permissions.ClassNetwork }

func (t *reverseGeocodeTool) Description() string {
	return "Turn coordinates into the nearest known place/address (OpenStreetMap). Give lat and lon; returns the place name, category and address at that point, or an honest not-found for open water/unmapped points. Never invent an address for coordinates."
}

func (t *reverseGeocodeTool) Definition() model.ToolDefinition {
	return model.ToolDefinition{
		Name:        t.Name(),
		Description: t.Description(),
		Parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"lat": map[string]any{"type": "number", "description": "Latitude, -90..90. Required."},
				"lon": map[string]any{"type": "number", "description": "Longitude, -180..180. Required."},
			},
			"required": []string{"lat", "lon"},
		},
	}
}

type reverseGeocodeArgs struct {
	Lat *float64 `json:"lat"`
	Lon *float64 `json:"lon"`
}

func (t *reverseGeocodeTool) Execute(ctx context.Context, args json.RawMessage) (string, error) {
	var a reverseGeocodeArgs
	if err := decodeArgs(t.Name(), args, &a); err != nil {
		return "", err
	}
	centre, _, _, err := t.svc.resolveCentre(ctx, t.Name(), "", "", a.Lat, a.Lon, true)
	if err != nil {
		return "", err
	}
	pl, found, err := t.svc.reverseGeocode(ctx, *centre)
	if err != nil {
		return "", locationToolError(t.Name(), ctx, err)
	}
	if !found {
		return fmt.Sprintf("reverse_geocode via %s: no known place at %s (open water or unmapped). Tell the user plainly; do not invent an address.\n%s",
			t.svc.provider.Name(), centre, locationAttribution), nil
	}
	return renderPlaces(fmt.Sprintf("reverse_geocode via %s: %s is", t.svc.provider.Name(), centre),
		[]place{pl}), nil
}

// ---------------------------------------------------------------- categories

// locationCategories is the allowlist behind place_nearby: each
// canonical category maps to fixed Overpass tag-filter chains
// (multiple chains are unioned). The category argument only ever
// SELECTS a row — model/user text is never interpolated into the
// Overpass QL, so a crafted category cannot inject a query.
var locationCategories = map[string][]string{
	"mosque":          {`["amenity"="place_of_worship"]["religion"="muslim"]`},
	"church":          {`["amenity"="place_of_worship"]["religion"="christian"]`},
	"temple":          {`["amenity"="place_of_worship"]["religion"~"^(hindu|buddhist|sikh)$"]`},
	"atm":             {`["amenity"="atm"]`},
	"bank":            {`["amenity"="bank"]`},
	"restaurant":      {`["amenity"="restaurant"]`},
	"cafe":            {`["amenity"="cafe"]`},
	"fast_food":       {`["amenity"="fast_food"]`},
	"food":            {`["amenity"="restaurant"]`, `["amenity"="cafe"]`, `["amenity"="fast_food"]`, `["amenity"="food_court"]`},
	"clinic":          {`["amenity"="clinic"]`, `["healthcare"="clinic"]`},
	"hospital":        {`["amenity"="hospital"]`},
	"pharmacy":        {`["amenity"="pharmacy"]`},
	"bus_stop":        {`["highway"="bus_stop"]`},
	"train_station":   {`["railway"="station"]`},
	"subway_entrance": {`["railway"="subway_entrance"]`},
	"supermarket":     {`["shop"="supermarket"]`},
	"convenience":     {`["shop"="convenience"]`},
	"market":          {`["amenity"="marketplace"]`},
	"school":          {`["amenity"="school"]`},
	"park":            {`["leisure"="park"]`},
	"fuel":            {`["amenity"="fuel"]`},
	"parking":         {`["amenity"="parking"]`},
	"toilet":          {`["amenity"="toilets"]`},
	"library":         {`["amenity"="library"]`},
	"post_office":     {`["amenity"="post_office"]`},
	"police":          {`["amenity"="police"]`},
	"hotel":           {`["tourism"="hotel"]`},
}

// locationCategoryAliases maps common spellings to canonical
// categories. Anything not here or in locationCategories is an
// invalid argument, with the supported list in the error.
var locationCategoryAliases = map[string]string{
	"masjid": "mosque", "gas_station": "fuel", "petrol": "fuel",
	"petrol_station": "fuel", "mrt": "train_station",
	"mrt_station": "train_station", "groceries": "supermarket",
	"washroom": "toilet", "restroom": "toilet", "eatery": "food",
	"hawker": "food", "doctor": "clinic", "busstop": "bus_stop",
}

// lookupLocationCategory normalises and resolves a category
// argument to its canonical name.
func lookupLocationCategory(raw string) (string, bool) {
	key := strings.NewReplacer(" ", "_", "-", "_").Replace(strings.ToLower(strings.TrimSpace(raw)))
	if _, ok := locationCategories[key]; ok {
		return key, true
	}
	if canon, ok := locationCategoryAliases[key]; ok {
		return canon, true
	}
	return "", false
}

// supportedLocationCategories renders the canonical list for
// descriptions and validation errors, sorted for stability.
func supportedLocationCategories() string {
	names := make([]string, 0, len(locationCategories))
	for name := range locationCategories {
		names = append(names, name)
	}
	sort.Strings(names)
	return strings.Join(names, ", ")
}

// overpassElement is one Overpass JSON element. Ways/relations
// carry a centre (out center); nodes carry lat/lon directly.
type overpassElement struct {
	Type   string   `json:"type"`
	Lat    *float64 `json:"lat"`
	Lon    *float64 `json:"lon"`
	Center *struct {
		Lat float64 `json:"lat"`
		Lon float64 `json:"lon"`
	} `json:"center"`
	Tags map[string]string `json:"tags"`
}

func (p *osmProvider) NearbyPlaces(ctx context.Context, category string, centre coords, radiusM int) ([]place, string, error) {
	filters, ok := locationCategories[category]
	if !ok {
		return nil, "", fmt.Errorf("%w: unknown category %q", errLocationProvider, category)
	}
	// Only validated numbers and fixed filter strings enter the
	// QL: radius/centre are formatted from typed values, the
	// filters come from the allowlist table above.
	var ql strings.Builder
	ql.WriteString("[out:json][timeout:12];(")
	for _, f := range filters {
		for _, kind := range []string{"node", "way", "relation"} {
			fmt.Fprintf(&ql, "%s%s(around:%d,%.6f,%.6f);", kind, f, radiusM, centre.Lat, centre.Lon)
		}
	}
	fmt.Fprintf(&ql, ");out center tags %d;", overpassCandidateCap)
	// Try each fixed Overpass instance in turn. The fallback
	// covers transport failures AND unusable answers (the main
	// instance has returned 502s, timeouts and HTML error pages
	// with a 200 — all seen live 2026-12-15): only a parseable,
	// error-free answer ends the loop.
	var raw struct {
		Elements []overpassElement `json:"elements"`
		Remark   string            `json:"remark"`
	}
	var err error
	for _, base := range p.overpassBases {
		var data []byte
		data, err = p.doJSON(ctx, "overpass", "Overpass", http.MethodPost,
			base+"/interpreter", url.Values{"data": {ql.String()}}, 15*time.Second)
		if err == nil {
			if jerr := json.Unmarshal(data, &raw); jerr != nil {
				err = fmt.Errorf("%w: cannot parse Overpass response: %v", errLocationProvider, jerr)
			} else if strings.Contains(strings.ToLower(raw.Remark), "error") {
				// Overpass reports query timeouts as a 200 +
				// remark with partial elements. Partial data
				// presented as complete would be a lie about
				// what is nearby: treat as instance failure.
				err = fmt.Errorf("%w: Overpass query failed: %s", errLocationProvider, providerErrorText(raw.Remark, 160))
			}
		}
		if err == nil {
			break
		}
		if ctx.Err() != nil {
			return nil, "", ctx.Err()
		}
	}
	if err != nil {
		// Overpass is down/slow/garbage: fall back to a bounded
		// Nominatim category search over the same OSM data. The
		// note travels into the result header so the answer
		// never pretends Overpass served it. If the fallback
		// also fails, the original Overpass error is reported
		// with the fallback failure named.
		places, notes, ferr := p.nominatimNearbyFallback(ctx, category, centre, radiusM)
		if ferr != nil {
			if ctx.Err() != nil {
				return nil, "", ctx.Err()
			}
			return nil, "", fmt.Errorf("%v (Nominatim fallback also failed: %v)", err, ferr)
		}
		note := "Overpass unavailable; Nominatim fallback"
		if len(notes) > 0 {
			note += "; " + strings.Join(notes, "; ")
		}
		return places, note, nil
	}
	places := make([]place, 0, len(raw.Elements))
	for _, el := range raw.Elements {
		var c coords
		switch {
		case el.Lat != nil && el.Lon != nil:
			c = coords{Lat: *el.Lat, Lon: *el.Lon}
		case el.Center != nil:
			c = coords{Lat: el.Center.Lat, Lon: el.Center.Lon}
		default:
			continue
		}
		if !c.valid() {
			continue
		}
		name := firstTag(el.Tags, "name", "name:en", "operator", "brand")
		if name == "" {
			name = "Unnamed " + strings.ReplaceAll(category, "_", " ")
		}
		address := strings.Join(nonEmpty(
			strings.TrimSpace(el.Tags["addr:housenumber"]+" "+el.Tags["addr:street"]),
			el.Tags["addr:city"], el.Tags["addr:postcode"]), ", ")
		places = append(places, place{
			Name:      providerFieldText(name, 120),
			Address:   providerFieldText(address, 200),
			Category:  strings.ReplaceAll(category, "_", " "),
			Coords:    c,
			DistanceM: -1,
		})
	}
	note := ""
	if len(raw.Elements) >= overpassCandidateCap {
		// The QL cap truncated the candidate set: "nearest
		// first" is only true among what came back.
		note = fmt.Sprintf("candidate list truncated at %d, may be incomplete — nearest among those returned", overpassCandidateCap)
	}
	return places, note, nil
}

// locationCategorySearchTerms maps a canonical category to the
// Nominatim search term for the nearby fallback. Categories not
// listed use their name with underscores as spaces.
var locationCategorySearchTerms = map[string]string{
	"food": "restaurant", "fuel": "petrol station",
	"train_station": "station", "toilet": "toilets",
	"subway_entrance": "subway entrance",
}

// locationCategoryNominatimTypes is the expected Nominatim
// class/type per canonical category — the fallback filter table
// (P2-1). A term search alone matches names, not kinds: "mosque"
// returns Mosque Street (highway/residential). Only results whose
// class/type match the category may be rendered under its header.
var locationCategoryNominatimTypes = map[string][][2]string{
	"mosque":          {{"amenity", "place_of_worship"}},
	"church":          {{"amenity", "place_of_worship"}},
	"temple":          {{"amenity", "place_of_worship"}},
	"atm":             {{"amenity", "atm"}},
	"bank":            {{"amenity", "bank"}},
	"restaurant":      {{"amenity", "restaurant"}},
	"cafe":            {{"amenity", "cafe"}},
	"fast_food":       {{"amenity", "fast_food"}},
	"food":            {{"amenity", "restaurant"}, {"amenity", "cafe"}, {"amenity", "fast_food"}, {"amenity", "food_court"}},
	"clinic":          {{"amenity", "clinic"}, {"healthcare", "clinic"}},
	"hospital":        {{"amenity", "hospital"}},
	"pharmacy":        {{"amenity", "pharmacy"}},
	"bus_stop":        {{"highway", "bus_stop"}},
	"train_station":   {{"railway", "station"}},
	"subway_entrance": {{"railway", "subway_entrance"}},
	"supermarket":     {{"shop", "supermarket"}},
	"convenience":     {{"shop", "convenience"}},
	"market":          {{"amenity", "marketplace"}},
	"school":          {{"amenity", "school"}},
	"park":            {{"leisure", "park"}},
	"fuel":            {{"amenity", "fuel"}},
	"parking":         {{"amenity", "parking"}},
	"toilet":          {{"amenity", "toilets"}},
	"library":         {{"amenity", "library"}},
	"post_office":     {{"amenity", "post_office"}},
	"police":          {{"amenity", "police"}},
	"hotel":           {{"tourism", "hotel"}},
}

// locationCategoryReligions: worship categories share
// amenity=place_of_worship, so class/type alone cannot tell a
// mosque from a church. When Nominatim extratags carry religion,
// it must match; when absent the result is kept but the note
// labels the subtype unverified.
var locationCategoryReligions = map[string][]string{
	"mosque": {"muslim"},
	"church": {"christian"},
	"temple": {"hindu", "buddhist", "sikh"},
}

// nominatimNearbyFallback is a bounded Nominatim search for the
// category term inside the radius box. Nominatim ranks by
// importance, not distance; the service measures, filters and
// sorts, so the rendered answer is still nearest-first among the
// candidates returned. Results are filtered to the category's
// expected class/type (and religion, when known); notes carry
// the honesty labels (unverified subtype, candidate truncation).
func (p *osmProvider) nominatimNearbyFallback(ctx context.Context, category string, centre coords, radiusM int) ([]place, []string, error) {
	term, ok := locationCategorySearchTerms[category]
	if !ok {
		term = strings.ReplaceAll(category, "_", " ")
	}
	latSpan := float64(radiusM) / 111000
	lonSpan := latSpan / math.Max(0.2, math.Cos(centre.Lat*math.Pi/180))
	q := url.Values{
		"q":              {term},
		"format":         {"jsonv2"},
		"addressdetails": {"1"},
		"extratags":      {"1"},
		"limit":          {strconv.Itoa(fallbackCandidateLimit)},
		"viewbox": {fmt.Sprintf("%f,%f,%f,%f",
			centre.Lon-lonSpan, centre.Lat+latSpan, centre.Lon+lonSpan, centre.Lat-latSpan)},
		"bounded": {"1"},
	}
	data, err := p.doJSON(ctx, "nominatim", "Nominatim", http.MethodGet,
		p.nominatimBase+"/search?"+q.Encode(), nil, 15*time.Second)
	if err != nil {
		return nil, nil, err
	}
	var raw []nominatimPlace
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, nil, fmt.Errorf("%w: cannot parse Nominatim fallback response: %v", errLocationProvider, err)
	}
	expected := locationCategoryNominatimTypes[category]
	religions := locationCategoryReligions[category]
	places := make([]place, 0, len(raw))
	unverified := false
	for _, n := range raw {
		match := false
		for _, ct := range expected {
			if n.Class == ct[0] && n.Type == ct[1] {
				match = true
				break
			}
		}
		if !match {
			continue
		}
		if len(religions) > 0 {
			religion := strings.ToLower(strings.TrimSpace(n.Extratags["religion"]))
			if religion == "" {
				unverified = true
			} else {
				known := false
				for _, r := range religions {
					if religion == r {
						known = true
						break
					}
				}
				if !known {
					continue
				}
			}
		}
		if pl, ok := n.toPlace(); ok {
			places = append(places, pl)
		}
	}
	var notes []string
	if unverified {
		notes = append(notes, "worship subtype unverified for some results (no religion tag)")
	}
	if len(raw) >= fallbackCandidateLimit {
		notes = append(notes, fmt.Sprintf("candidate list truncated at %d, may be incomplete — nearest among those returned", fallbackCandidateLimit))
	}
	return places, notes, nil
}

func firstTag(tags map[string]string, keys ...string) string {
	for _, k := range keys {
		if v := strings.TrimSpace(tags[k]); v != "" {
			return v
		}
	}
	return ""
}

func nonEmpty(parts ...string) []string {
	out := parts[:0]
	for _, s := range parts {
		if strings.TrimSpace(s) != "" {
			out = append(out, strings.TrimSpace(s))
		}
	}
	return out
}

// ---------------------------------------------------------------- place_nearby

const (
	defaultNearbyRadiusM = 1000
	minNearbyRadiusM     = 100
	maxNearbyRadiusM     = 10000
)

type placeNearbyTool struct {
	svc *locationService
}

func (t *placeNearbyTool) Name() string { return "place_nearby" }

// RiskClass declares the tool network: the category and the
// centre coordinates leave the machine to the location provider.
func (t *placeNearbyTool) RiskClass() permissions.Class { return permissions.ClassNetwork }

func (t *placeNearbyTool) Description() string {
	return "Find places of a kind near a location (OpenStreetMap), nearest first with distances. Give category plus exactly one centre: origin:\"shared\" (the user's shared location, only when they shared it this turn), near (a place/area name) or lat+lon; radius_m defaults to 1000 (max 10000). Categories: " + supportedLocationCategories() + ". Use for \"কাছে মসজিদ কোথায়\" / nearest ATM / food near me — but the centre must be known: if the user has not shared their location, first ask them to share it (/location on Telegram) or name an area — if they decline, use the area name; never guess coordinates. Empty or failed results are reported honestly; never invent places."
}

func (t *placeNearbyTool) Definition() model.ToolDefinition {
	return model.ToolDefinition{
		Name:        t.Name(),
		Description: t.Description(),
		Parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"category": map[string]any{"type": "string", "description": "Kind of place: " + supportedLocationCategories() + ". Required."},
				"origin":   map[string]any{"type": "string", "description": "\"shared\" = the user's consented shared location. Exactly one of origin/near/lat+lon is required."},
				"near":     map[string]any{"type": "string", "description": "Area/place name to search around, e.g. \"Kaki Bukit Singapore\"."},
				"lat":      map[string]any{"type": "number", "description": "Centre latitude (with lon)."},
				"lon":      map[string]any{"type": "number", "description": "Centre longitude (with lat)."},
				"radius_m": map[string]any{"type": "integer", "description": "Search radius in metres. Default 1000, max 10000."},
				"limit":    map[string]any{"type": "integer", "description": "Maximum results. Default 5, max 10."},
			},
			"required": []string{"category"},
		},
	}
}

type placeNearbyArgs struct {
	Category string   `json:"category"`
	Origin   string   `json:"origin,omitempty"`
	Near     string   `json:"near,omitempty"`
	Lat      *float64 `json:"lat,omitempty"`
	Lon      *float64 `json:"lon,omitempty"`
	RadiusM  *int     `json:"radius_m,omitempty"`
	Limit    *int     `json:"limit,omitempty"`
}

func (t *placeNearbyTool) Execute(ctx context.Context, args json.RawMessage) (string, error) {
	var a placeNearbyArgs
	if err := decodeArgs(t.Name(), args, &a); err != nil {
		return "", err
	}
	category, ok := lookupLocationCategory(a.Category)
	if !ok {
		return "", &ToolError{Tool: t.Name(), Kind: "invalid_args", Err: fmt.Errorf("unknown category %q; supported: %s", truncateLocationField(a.Category, 60), supportedLocationCategories())}
	}
	radiusM := defaultNearbyRadiusM
	if a.RadiusM != nil {
		if *a.RadiusM <= 0 {
			return "", &ToolError{Tool: t.Name(), Kind: "invalid_args", Err: fmt.Errorf("radius_m must be positive")}
		}
		radiusM = *a.RadiusM
		if radiusM < minNearbyRadiusM {
			radiusM = minNearbyRadiusM
		}
		if radiusM > maxNearbyRadiusM {
			radiusM = maxNearbyRadiusM
		}
	}
	centre, centreName, shared, err := t.svc.resolveCentre(ctx, t.Name(), a.Near, a.Origin, a.Lat, a.Lon, true)
	if err != nil {
		return "", err
	}
	places, note, err := t.svc.nearby(ctx, category, *centre, radiusM, clampLocationLimit(a.Limit), shared)
	if err != nil {
		return "", locationToolError(t.Name(), ctx, err)
	}
	label := strings.ReplaceAll(category, "_", " ")
	if note != "" {
		note = " [" + note + "]"
	}
	if len(places) == 0 {
		return fmt.Sprintf("place_nearby via %s%s: no %s found within %s of %s. Widen radius_m or tell the user none was found nearby — do not invent one.\n%s",
			t.svc.provider.Name(), note, label, formatDistanceM(float64(radiusM)), centreLabel(centre, centreName, shared), locationAttribution), nil
	}
	return renderPlaces(fmt.Sprintf("place_nearby via %s%s: %d %s within %s of %s, nearest first",
		t.svc.provider.Name(), note, len(places), label, formatDistanceM(float64(radiusM)), centreLabel(centre, centreName, shared)), places), nil
}

// ---------------------------------------------------------------- route (OSRM)

// osrmProfiles maps route modes to the OSM.de routing instances.
// The public router.project-osrm.org serves cars only; the OSM.de
// instances serve foot/bike/car on the same OSRM API shape.
var osrmProfiles = map[string]string{
	"walk":  "routed-foot",
	"drive": "routed-car",
	"bike":  "routed-bike",
}

func (p *osmProvider) Route(ctx context.Context, from, to coords, mode string) (routeResult, error) {
	profile, ok := osrmProfiles[mode]
	if !ok {
		return routeResult{}, fmt.Errorf("%w: unknown route mode %q", errLocationProvider, mode)
	}
	// OSRM coordinate order is lon,lat — the reverse of every
	// other API here. Formatted from typed values only.
	path := fmt.Sprintf("%s/%s/route/v1/driving/%.6f,%.6f;%.6f,%.6f?overview=false&steps=true",
		p.osrmBase, profile, from.Lon, from.Lat, to.Lon, to.Lat)
	data, err := p.doJSON(ctx, "osrm", "OSRM", http.MethodGet, path, nil, 15*time.Second)
	if err != nil {
		return routeResult{}, err
	}
	var raw struct {
		Code    string `json:"code"`
		Message string `json:"message"`
		Routes  []struct {
			Distance float64 `json:"distance"`
			Duration float64 `json:"duration"`
			Legs     []struct {
				Steps []struct {
					Name     string  `json:"name"`
					Distance float64 `json:"distance"`
					Maneuver struct {
						Type     string `json:"type"`
						Modifier string `json:"modifier"`
					} `json:"maneuver"`
				} `json:"steps"`
			} `json:"legs"`
		} `json:"routes"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return routeResult{}, fmt.Errorf("%w: cannot parse OSRM response: %v", errLocationProvider, err)
	}
	if raw.Code == "NoRoute" || raw.Code == "NoSegment" {
		return routeResult{Found: false}, nil
	}
	if raw.Code != "Ok" || len(raw.Routes) == 0 {
		return routeResult{}, fmt.Errorf("%w: OSRM answered code %q %s", errLocationProvider, providerErrorText(raw.Code, 40), providerErrorText(raw.Message, 120))
	}
	r := raw.Routes[0]
	if !validRouteMeasure(r.Distance, r.Duration) {
		return routeResult{}, fmt.Errorf("%w: OSRM returned implausible distance/duration (%v m, %v s)", errLocationProvider, r.Distance, r.Duration)
	}
	res := routeResult{Found: true, DistanceM: r.Distance, DurationS: r.Duration}
	for _, leg := range r.Legs {
		for _, st := range leg.Steps {
			if math.IsNaN(st.Distance) || math.IsInf(st.Distance, 0) || st.Distance < 0 || st.Distance > maxRouteDistanceM {
				return routeResult{}, fmt.Errorf("%w: OSRM returned implausible step distance %v m", errLocationProvider, st.Distance)
			}
			res.Steps = append(res.Steps, routeStep{
				Instruction: osrmInstruction(st.Maneuver.Type, st.Maneuver.Modifier, st.Name),
				DistanceM:   st.Distance,
			})
		}
	}
	return res, nil
}

const (
	// maxRouteDistanceM: no road route exceeds Earth's
	// circumference (~40,075 km); beyond that is garbage data.
	maxRouteDistanceM = 40_100_000
	// maxRouteDurationS: 30 days of continuous travel.
	maxRouteDurationS = 30 * 24 * 3600
	// maxRouteSpeedMS: ~1,260 km/h — faster than any road mode
	// here (walk/bike/drive), so an implied speed above it means
	// the distance/duration pair is implausible.
	maxRouteSpeedMS = 350
)

// validRouteMeasure rejects negative, non-finite or absurd
// provider distance/duration instead of rendering them as fact.
func validRouteMeasure(distanceM, durationS float64) bool {
	if math.IsNaN(distanceM) || math.IsNaN(durationS) ||
		math.IsInf(distanceM, 0) || math.IsInf(durationS, 0) ||
		distanceM < 0 || durationS < 0 ||
		distanceM > maxRouteDistanceM || durationS > maxRouteDurationS {
		return false
	}
	if durationS == 0 {
		return distanceM < 1000
	}
	return distanceM/durationS <= maxRouteSpeedMS
}

// osrmInstruction renders one maneuver compactly: "turn left onto
// Ubi Avenue 2", "depart on Kaki Bukit Avenue 1", "arrive".
func osrmInstruction(maneuverType, modifier, name string) string {
	name = providerFieldText(name, 80)
	var verb string
	switch maneuverType {
	case "depart":
		verb = "depart"
	case "arrive":
		return "arrive at destination"
	case "turn", "end of road", "fork":
		verb = "turn"
	case "continue", "new name":
		verb = "continue"
	case "merge":
		verb = "merge"
	case "roundabout", "rotary":
		verb = "take the roundabout"
	default:
		// Unknown maneuver types are provider text: bounded and
		// sanitised like every other provider string, never
		// rendered verbatim.
		verb = providerFieldText(strings.ReplaceAll(maneuverType, "_", " "), 40)
		if verb == "" {
			verb = "continue"
		}
	}
	if modifier = providerFieldText(modifier, 30); modifier != "" && maneuverType != "depart" {
		verb += " " + modifier
	}
	if name == "" {
		return verb
	}
	if maneuverType == "depart" || maneuverType == "continue" {
		return verb + " on " + name
	}
	return verb + " onto " + name
}

// formatDurationS renders seconds the way a person reads them.
func formatDurationS(s float64) string {
	if s < 60 {
		return "under 1 min"
	}
	mins := int(math.Round(s / 60))
	if mins < 60 {
		return fmt.Sprintf("%d min", mins)
	}
	return fmt.Sprintf("%d h %d min", mins/60, mins%60)
}

type routeTool struct {
	svc *locationService
}

func (t *routeTool) Name() string { return "route" }

// RiskClass declares the tool network: both endpoints leave the
// machine to the location provider.
func (t *routeTool) RiskClass() permissions.Class { return permissions.ClassNetwork }

func (t *routeTool) Description() string {
	return "Directions, distance and travel time between two places (OpenStreetMap OSRM). from/to are place names, \"lat,lon\", or \"shared\" (the user's shared location, e.g. from:\"shared\"); mode is walk (default), drive or bike. Use for \"CDC Ubi যেতে কতক্ষণ\" — but both endpoints must be known: if the user's starting point is unknown, ask them to share their location (/location on Telegram) or name a place, never guess it. If an endpoint name is not found, web_search its official address and route to that address. Travel time is the provider's estimate without live traffic; say so. No-route and failures are reported honestly; never invent a route or time."
}

func (t *routeTool) Definition() model.ToolDefinition {
	return model.ToolDefinition{
		Name:        t.Name(),
		Description: t.Description(),
		Parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"from": map[string]any{"type": "string", "description": "Start: \"shared\" (user's shared location), place name or \"lat,lon\". Required."},
				"to":   map[string]any{"type": "string", "description": "Destination place name or \"lat,lon\", e.g. \"CDC Ubi\". Required."},
				"mode": map[string]any{"type": "string", "description": "walk (default), drive or bike."},
			},
			"required": []string{"from", "to"},
		},
	}
}

type routeArgs struct {
	From string `json:"from"`
	To   string `json:"to"`
	Mode string `json:"mode,omitempty"`
}

const maxRouteStepsRendered = 12

func (t *routeTool) Execute(ctx context.Context, args json.RawMessage) (string, error) {
	var a routeArgs
	if err := decodeArgs(t.Name(), args, &a); err != nil {
		return "", err
	}
	mode := strings.ToLower(strings.TrimSpace(a.Mode))
	if mode == "" {
		mode = "walk"
	}
	if _, ok := osrmProfiles[mode]; !ok {
		return "", &ToolError{Tool: t.Name(), Kind: "invalid_args", Err: fmt.Errorf("unknown mode %q; use walk, drive or bike", truncateLocationField(a.Mode, 40))}
	}
	if foldLocationKey(a.From) != "" && foldLocationKey(a.From) == foldLocationKey(a.To) {
		return "", &ToolError{Tool: t.Name(), Kind: "invalid_args", Err: fmt.Errorf("from and to are the same place")}
	}
	from, fromName, fromShared, err := t.svc.resolveEndpoint(ctx, t.Name(), "from", a.From)
	if err != nil {
		return "", err
	}
	to, toName, toShared, err := t.svc.resolveEndpoint(ctx, t.Name(), "to", a.To)
	if err != nil {
		return "", err
	}
	if haversineM(from, to) < 25 {
		return fmt.Sprintf("route via %s: %s and %s are the same place (under 25 m apart) — no travel needed.\n%s",
			t.svc.provider.Name(), fromName, toName, locationAttribution), nil
	}
	res, err := t.svc.route(ctx, from, to, mode, fromShared || toShared)
	if err != nil {
		return "", locationToolError(t.Name(), ctx, err)
	}
	if !res.Found {
		return fmt.Sprintf("route via %s: no %s route found from %s to %s. The provider could not connect them — tell the user plainly, do not invent directions or a travel time.\n%s",
			t.svc.provider.Name(), mode, fromName, toName, locationAttribution), nil
	}
	var b strings.Builder
	fmt.Fprintf(&b, "route via %s: %s from %s to %s — %s, about %s (provider estimate, no live traffic)",
		t.svc.provider.Name(), mode, fromName, toName,
		formatDistanceM(res.DistanceM), formatDurationS(res.DurationS))
	// Drop tiny unnamed maneuvers (foot profiles emit a turn
	// every few metres with no road name): they bury the steps
	// that matter. Named and longer steps always stay.
	steps := make([]routeStep, 0, len(res.Steps))
	for _, st := range res.Steps {
		unnamed := !strings.Contains(st.Instruction, " onto ") && !strings.Contains(st.Instruction, " on ")
		if unnamed && st.DistanceM < 20 && st.Instruction != "arrive at destination" {
			continue
		}
		steps = append(steps, st)
	}
	extra := 0
	if len(steps) > maxRouteStepsRendered {
		extra = len(steps) - maxRouteStepsRendered
		steps = steps[:maxRouteStepsRendered]
	}
	for i, st := range steps {
		fmt.Fprintf(&b, "\n%d. %s", i+1, st.Instruction)
		if st.DistanceM >= 10 {
			fmt.Fprintf(&b, " (%s)", formatDistanceM(st.DistanceM))
		}
	}
	if extra > 0 {
		fmt.Fprintf(&b, "\n…and %d more steps", extra)
	}
	b.WriteString("\n" + locationAttribution)
	return b.String(), nil
}
