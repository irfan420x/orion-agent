// Package controlui serves Orion's minimal localhost control UI
// (M-E6, P2-18). Deliberately much narrower than a general web
// dashboard: read-only status and a redacted log tail, plus ONE
// mutating action — restart, through the daemon's existing
// exit-42 path.
//
// Safety shape, all by construction:
//   - OFF by default: Start returns (nil, nil) unless the operator
//     opts in via config (control_ui.enabled).
//   - Loopback-only bind: LoopbackHost is a constant, not a config
//     value, so no configuration can listen on 0.0.0.0 or any other
//     interface (the same guard as internal/debug). A non-loopback
//     Host header is refused too, which blocks DNS rebinding.
//   - Restart requires POST + a per-boot random owner token
//     (printed once to the daemon's stderr/journal at startup,
//     never served on any page) + a separate per-boot CSRF token
//     embedded in the form. An Origin header that is not this
//     UI's own (http scheme, no userinfo, loopback host, this
//     server's port, absent port meaning :80) is refused. Either token alone
//     is useless.
//   - Location sharing (owner order 2026-12-15): a button calls
//     the browser's geolocation prompt; only an explicit grant
//     POSTs coordinates to /location, gated by the same owner +
//     CSRF tokens as restart, into the shared origin store with
//     30-minute expiry for nearby searches. Declining stores
//     nothing. The UI has no chat surface — the grant is spent
//     only by the owner's own Telegram turns (never Discord or
//     another sender; the CLI is a separate process with its own
//     store and cannot spend it), which the section text
//     discloses. /location status/clear cover the grant.
//   - No config editing, no secret display: every status string
//     and log line passes through security.RedactSecrets (plus a
//     literal scrub of this boot's own tokens) and html/template
//     escaping before it reaches the page.
//   - Embedded assets only (go:embed): no CDN, no external
//     requests, works offline. CSP is default-src 'none' with
//     same-origin style/script, frame-ancestors 'none',
//     form-action 'self'; responses are no-store + nosniff.
package controlui

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	_ "embed"
	"encoding/hex"
	"fmt"
	"html/template"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/irfan/orion/internal/origin"
	"github.com/irfan/orion/internal/security"
)

// DefaultPort is used when the operator enables the UI without
// choosing a port (config control_ui.port 0).
const DefaultPort = 8787

// LoopbackHost is the only interface the control UI ever binds.
const LoopbackHost = "127.0.0.1"

const (
	maxLogLines   = 200 // tail cap for /logs
	maxUsageLines = 20  // recent turn-usage lines on /
	maxLineRunes  = 500 // per-line truncation before render
	maxBodyBytes  = 4096
	// maxFailedRestarts caps token guessing for one boot: after
	// this many refused POSTs, restart is refused for the rest of
	// the boot (the owner can still /restart from Telegram). The
	// token is 256-bit random, so this is defence in depth, not
	// the primary barrier.
	maxFailedRestarts = 30
)

//go:embed assets/index.html
var indexHTML string

//go:embed assets/logs.html
var logsHTML string

//go:embed assets/style.css
var styleCSS string

//go:embed assets/app.js
var appJS string

var (
	indexTmpl = template.Must(template.New("index").Parse(indexHTML))
	logsTmpl  = template.Must(template.New("logs").Parse(logsHTML))
)

// Status is the read-only snapshot rendered on /. Every string is
// redacted by the server before rendering, so callers may pass
// raw values; they must still never pass a secret on purpose —
// redaction is a safety net, not a licence.
type Status struct {
	Bot         string // e.g. "@orion_bot"
	Provider    string
	Model       string
	Version     string
	StartedAt   time.Time // uptime is computed from this
	PollHealth  string    // one-line poller snapshot
	BudgetToday string    // preformatted, e.g. "1,234 / unlimited (owner chat)"
	SkillsCount int
	RecentUsage []string // recent turn-usage lines (redacted on render)
}

// Config is the control UI's configuration. Status/Logs are
// called per request and may be nil (empty snapshot). Restart is
// the daemon's exit-42 restart trigger; nil hides the form and
// refuses POST /restart.
type Config struct {
	Enabled bool
	// Port is the TCP port on LoopbackHost. 0 means ephemeral —
	// the daemon resolves 0 to DefaultPort before calling Start,
	// so a daemon always listens on a known port; 0 is the
	// test-friendly form.
	Port    int
	Status  func() Status
	Logs    func() []string
	Restart func()
	// Origins is the shared consented-location store the
	// geolocation grant lands in (internal/origin). Nil hides
	// the share section and refuses POST /location.
	Origins *origin.Store
}

// Server is a running control UI. Addr is the actual listen
// address (loopback by construction). BootToken is this boot's
// owner token: the daemon prints it once to stderr so the owner
// can paste it into the restart form; it is never served over
// HTTP and dies with the process.
type Server struct {
	Addr      string
	BootToken string

	srv       *http.Server
	ln        net.Listener
	tokenHash [sha256.Size]byte
	csrfToken string
	cfg       Config

	mu            sync.Mutex
	failedRestart int
}

// Start launches the control UI. When !cfg.Enabled it returns
// (nil, nil): no listener. An out-of-range port or bind failure
// returns an error and leaves nothing listening.
func Start(cfg Config) (*Server, error) {
	if !cfg.Enabled {
		return nil, nil
	}
	if cfg.Port < 0 || cfg.Port > 65535 {
		return nil, fmt.Errorf("controlui: port %d is out of range (0-65535)", cfg.Port)
	}
	token, err := randomToken()
	if err != nil {
		return nil, fmt.Errorf("controlui: owner token: %w", err)
	}
	csrf, err := randomToken()
	if err != nil {
		return nil, fmt.Errorf("controlui: csrf token: %w", err)
	}
	s := &Server{
		BootToken: token,
		tokenHash: sha256.Sum256([]byte(token)),
		csrfToken: csrf,
		cfg:       cfg,
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/", s.handleIndex)
	mux.HandleFunc("/logs", s.handleLogs)
	mux.HandleFunc("/restart", s.handleRestart)
	mux.HandleFunc("/location", s.handleLocation)
	mux.HandleFunc("/static/style.css", serveAsset("text/css; charset=utf-8", styleCSS))
	mux.HandleFunc("/static/app.js", serveAsset("text/javascript; charset=utf-8", appJS))
	ln, err := net.Listen("tcp", net.JoinHostPort(LoopbackHost, strconv.Itoa(cfg.Port)))
	if err != nil {
		return nil, fmt.Errorf("controlui: listen %s:%d: %w", LoopbackHost, cfg.Port, err)
	}
	s.Addr = ln.Addr().String()
	s.ln = ln
	s.srv = &http.Server{
		Handler:           s.guard(mux),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      10 * time.Second,
		IdleTimeout:       60 * time.Second,
	}
	go func() { _ = s.srv.Serve(ln) }()
	return s, nil
}

// Close shuts the UI down. Safe on a nil *Server and safe to
// call more than once.
func (s *Server) Close() error {
	if s == nil || s.srv == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	err := s.srv.Shutdown(ctx)
	if s.ln != nil {
		_ = s.ln.Close()
	}
	if err != nil {
		_ = s.srv.Close()
		return err
	}
	return nil
}

func randomToken() (string, error) {
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(b[:]), nil
}

// guard applies the hardening headers and the loopback Host check
// (DNS-rebinding defence) to every route.
func (s *Server) guard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy",
			"default-src 'none'; style-src 'self'; script-src 'self'; connect-src 'self'; "+
				"base-uri 'none'; form-action 'self'; frame-ancestors 'none'")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Cache-Control", "no-store")
		if !isLoopbackHost(r.Host) {
			http.Error(w, "forbidden: loopback only", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// isLoopbackHost reports whether a Host header names this machine
// exactly: 127.0.0.1, localhost, or [::1], each with an optional
// numeric port in 1-65535 (controlui1264, mirroring dbghost1263).
// Trailing junk after ']', empty/non-numeric/out-of-range ports,
// userinfo-shaped forms, suffix spoofs (localhost.evil.example),
// and unbracketed "::1:port" are refused — the previous version
// ignored everything after ']' and after the last ':', so forged
// Hosts like "[::1]junk" and "localhost:evil" passed the
// DNS-rebinding guard. The bare "::1" form stays accepted because
// validOrigin passes url.URL.Hostname(), which strips brackets.
func isLoopbackHost(host string) bool {
	h := host
	if h == "::1" { // bare form (url.URL.Hostname strips brackets)
		return true
	}
	if strings.HasPrefix(h, "[") {
		end := strings.Index(h, "]")
		if end < 0 {
			return false
		}
		if rest := h[end+1:]; rest != "" {
			if !strings.HasPrefix(rest, ":") || !validHostPort(rest[1:]) {
				return false
			}
		}
		h = h[1:end]
	} else {
		if strings.ContainsAny(h, "@[]") {
			return false
		}
		if i := strings.LastIndex(h, ":"); i >= 0 {
			if !validHostPort(h[i+1:]) {
				return false
			}
			h = h[:i]
			if strings.Contains(h, ":") {
				return false
			}
		}
	}
	switch strings.ToLower(h) {
	case "127.0.0.1", "localhost", "::1":
		return true
	}
	return false
}

func validHostPort(s string) bool {
	if s == "" || len(s) > 5 {
		return false
	}
	for _, c := range s {
		if c < '0' || c > '9' {
			return false
		}
	}
	n, err := strconv.Atoi(s)
	return err == nil && n >= 1 && n <= 65535
}

func serveAsset(contentType, body string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		w.Header().Set("Content-Type", contentType)
		_, _ = w.Write([]byte(body))
	}
}

// scrub redacts secrets from one rendered string: the shared
// secret scanner, plus this boot's own tokens literally (they
// must never appear on a page even if a log line captured them).
func (s *Server) scrub(text string) string {
	text = security.RedactSecrets(text)
	text = strings.ReplaceAll(text, s.BootToken, security.Redacted)
	text = strings.ReplaceAll(text, s.csrfToken, security.Redacted)
	if r := []rune(text); len(r) > maxLineRunes {
		text = string(r[:maxLineRunes]) + "…"
	}
	return text
}

func (s *Server) scrubLines(lines []string, cap int) []string {
	if len(lines) > cap {
		lines = lines[len(lines)-cap:]
	}
	out := make([]string, 0, len(lines))
	for _, line := range lines {
		out = append(out, s.scrub(line))
	}
	return out
}

type indexData struct {
	Bot, Provider, Model, Version, Uptime, PollHealth, BudgetToday string
	SkillsCount                                                    int
	RecentUsage                                                    []string
	CSRFToken                                                      string
	CanRestart                                                     bool
	CanShareLocation                                               bool
}

func (s *Server) handleIndex(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var st Status
	if s.cfg.Status != nil {
		st = s.cfg.Status()
	}
	uptime := "unknown"
	if !st.StartedAt.IsZero() {
		uptime = time.Since(st.StartedAt).Round(time.Second).String()
	}
	data := indexData{
		Bot: s.scrub(st.Bot), Provider: s.scrub(st.Provider),
		Model: s.scrub(st.Model), Version: s.scrub(st.Version),
		Uptime: uptime, PollHealth: s.scrub(st.PollHealth),
		BudgetToday: s.scrub(st.BudgetToday), SkillsCount: st.SkillsCount,
		RecentUsage:      s.scrubLines(st.RecentUsage, maxUsageLines),
		CSRFToken:        s.csrfToken,
		CanRestart:       s.cfg.Restart != nil,
		CanShareLocation: s.cfg.Origins != nil,
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_ = indexTmpl.Execute(w, data)
}

func (s *Server) handleLogs(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var lines []string
	if s.cfg.Logs != nil {
		lines = s.cfg.Logs()
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_ = logsTmpl.Execute(w, struct{ Lines []string }{s.scrubLines(lines, maxLogLines)})
}

// handleRestart is the only mutating route. It requires POST, a
// same-origin (or absent) Origin, the CSRF token from the form,
// and the per-boot owner token — all constant-time compared.
// Success answers 202 first, then fires the daemon's restart
// trigger (the exit-42 path) from a goroutine so the response
// reaches the browser before the process winds down.
func (s *Server) handleRestart(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if origin := r.Header.Get("Origin"); origin != "" && !s.validOrigin(origin) {
		http.Error(w, "forbidden: cross-origin", http.StatusForbidden)
		return
	}
	s.mu.Lock()
	locked := s.failedRestart >= maxFailedRestarts
	s.mu.Unlock()
	if locked {
		http.Error(w, "forbidden: too many failed attempts this boot", http.StatusTooManyRequests)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)
	if err := r.ParseForm(); err != nil {
		s.noteFailure()
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	csrfOK := subtle.ConstantTimeCompare([]byte(r.PostFormValue("csrf_token")), []byte(s.csrfToken)) == 1
	gotHash := sha256.Sum256([]byte(r.PostFormValue("owner_token")))
	tokenOK := subtle.ConstantTimeCompare(gotHash[:], s.tokenHash[:]) == 1
	if !csrfOK || !tokenOK || s.cfg.Restart == nil {
		s.noteFailure()
		http.Error(w, "forbidden: restart requires the per-boot owner token", http.StatusForbidden)
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(http.StatusAccepted)
	_, _ = w.Write([]byte("Restart requested. The daemon will restart (supervisor exit, or re-exec in place when unsupervised); this page's token dies with the old process.\n"))
	if f, ok := w.(http.Flusher); ok {
		f.Flush()
	}
	go s.cfg.Restart()
}

// validOrigin reports whether an Origin header names this UI
// itself: http scheme (the UI serves plain HTTP on loopback), no
// userinfo, a loopback host, no path/query/fragment (a serialized
// Origin has none), and this server's actual listen port. An
// absent port means the scheme default 80 — a serialized Origin
// omits the port only then — so "http://localhost" is a port-80
// origin, not this UI on another port (originport1265; the old
// compare-only-when-present form accepted implicit :80 while
// refusing explicit :80). Anything else is cross-origin for
// restart purposes, valid tokens or not.
func (s *Server) validOrigin(origin string) bool {
	u, err := url.Parse(origin)
	if err != nil || u.Scheme != "http" || u.User != nil || !isLoopbackHost(u.Hostname()) {
		return false
	}
	if u.Path != "" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || strings.HasSuffix(u.Host, ":") {
		return false
	}
	originPort := 80 // scheme default, implied by an absent port
	if p := u.Port(); p != "" {
		n, err := strconv.Atoi(p)
		if err != nil {
			return false
		}
		originPort = n
	}
	_, serverPort, err := net.SplitHostPort(s.Addr)
	if err != nil {
		return false
	}
	want, err := strconv.Atoi(serverPort)
	return err == nil && originPort == want
}

func (s *Server) noteFailure() {
	s.mu.Lock()
	s.failedRestart++
	s.mu.Unlock()
}

// LogRing is a bounded in-memory tail of log lines, safe for
// concurrent use. It implements io.Writer so the daemon can tee
// its app logger into it (only when the UI is enabled — with the
// UI off nothing extra is retained). Lines are stored raw;
// redaction happens at render time in the handlers above.
type LogRing struct {
	mu      sync.Mutex
	cap     int
	lines   []string
	partial strings.Builder
}

// NewLogRing returns a ring holding at most cap lines (cap <= 0
// means maxLogLines).
func NewLogRing(cap int) *LogRing {
	if cap <= 0 {
		cap = maxLogLines
	}
	return &LogRing{cap: cap}
}

// Write buffers partial lines until their newline, like a
// terminal would show them.
func (r *LogRing) Write(p []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, b := range p {
		if b == '\n' {
			r.lines = append(r.lines, r.partial.String())
			r.partial.Reset()
			if len(r.lines) > r.cap {
				r.lines = append([]string(nil), r.lines[len(r.lines)-r.cap:]...)
			}
		} else if r.partial.Len() < 8192 {
			// Cap a never-terminated line so a pathological log
			// write cannot grow the ring without bound.
			r.partial.WriteByte(b)
		}
	}
	return len(p), nil
}

// Lines returns a copy of the retained tail, oldest first.
func (r *LogRing) Lines() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.lines...)
}

// RecentUsage returns the last n retained turn-usage lines
// (the M-A1 "turn usage" log lines), oldest first.
func (r *LogRing) RecentUsage(n int) []string {
	var out []string
	for _, line := range r.Lines() {
		if strings.Contains(line, "turn usage") {
			out = append(out, line)
		}
	}
	if n > 0 && len(out) > n {
		out = out[len(out)-n:]
	}
	return out
}

// handleLocation accepts one browser-geolocation grant. It is a
// mutating route with restart's exact gate: POST, same-origin,
// CSRF token, per-boot owner token, shared failure lockout. The
// coordinates go into the origin store under the control-UI key
// with DefaultTTL expiry — memory only, spent by nearby/route
// searches the owner asks for, never logged here.
func (s *Server) handleLocation(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if s.cfg.Origins == nil {
		http.Error(w, "location sharing is not wired", http.StatusNotImplemented)
		return
	}
	if originHdr := r.Header.Get("Origin"); originHdr != "" && !s.validOrigin(originHdr) {
		http.Error(w, "forbidden: cross-origin", http.StatusForbidden)
		return
	}
	s.mu.Lock()
	locked := s.failedRestart >= maxFailedRestarts
	s.mu.Unlock()
	if locked {
		http.Error(w, "forbidden: too many failed attempts this boot", http.StatusTooManyRequests)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)
	if err := r.ParseForm(); err != nil {
		s.noteFailure()
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	csrfOK := subtle.ConstantTimeCompare([]byte(r.PostFormValue("csrf_token")), []byte(s.csrfToken)) == 1
	gotHash := sha256.Sum256([]byte(r.PostFormValue("owner_token")))
	tokenOK := subtle.ConstantTimeCompare(gotHash[:], s.tokenHash[:]) == 1
	if !csrfOK || !tokenOK {
		s.noteFailure()
		http.Error(w, "forbidden: location sharing requires the per-boot owner token", http.StatusForbidden)
		return
	}
	lat, errLat := strconv.ParseFloat(r.PostFormValue("lat"), 64)
	lon, errLon := strconv.ParseFloat(r.PostFormValue("lon"), 64)
	if errLat != nil || errLon != nil {
		http.Error(w, "bad coordinates", http.StatusBadRequest)
		return
	}
	o := origin.Origin{Lat: lat, Lon: lon, HasCoords: true, Source: origin.SourceBrowserGeolocation}
	if err := s.cfg.Origins.Put(origin.ControlUIOwnerKey(), o, 0); err != nil {
		http.Error(w, "bad coordinates", http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(http.StatusAccepted)
	_, _ = w.Write([]byte("Location shared for 30 minutes for nearby searches. Ask Orion on Telegram, e.g. \"nearby mosque?\". Clear it with /location clear.\n"))
}
