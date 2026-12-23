// Package debug serves Orion's optional pprof/debug endpoint
// (F-A3-2). Before rc21 the daemon exposed no debug endpoint at
// all, so goroutine count, heap allocation and GC behaviour were
// not observable on a running daemon (the perf audit could only
// proxy them with OS thread counts and scratch benchmarks).
//
// The endpoint is OFF by default and opt-in only: Start returns
// (nil, nil) — no listener — unless the operator enables it in
// config (debug.pprof_enabled). When enabled it binds
// 127.0.0.1 only — LoopbackHost is a constant, not a config
// value, so no configuration can make it listen on 0.0.0.0 or
// any other interface — and serves ONLY the standard
// net/http/pprof handlers under /debug/pprof/ (index, goroutine,
// heap, threadcreate, block, mutex, cmdline, profile, symbol,
// trace). There is no other route except the optional /debug/poll-health
// below: a request outside /debug/pprof/ (and /debug/poll-health, when
// enabled) gets 404, and no config, secret, or application data is ever
// served.
//
// A note on what pprof can show: the profiles are runtime
// diagnostics (stack traces, allocation sizes, GC stats). The
// profile format carries no object contents and no config dump,
// but a goroutine stack can name functions and arguments that
// are in flight at the moment of the dump. The endpoint is
// therefore localhost-only and opt-in, for use on a machine the
// operator trusts — it is not a remote diagnostic interface.
// Enabling it does not weaken the sandbox: the server runs in
// the daemon process, outside any shell_exec sandbox, and touches
// no sandbox state.
//
// Hardening (dbghost1263): every route also refuses a
// non-loopback Host header — binding 127.0.0.1 alone does not
// stop DNS rebinding from making profiles readable cross-site,
// the same defence controlui's guard applies.
//
// Hardening (F-A16-8): the server carries explicit timeouts
// (ServerReadTimeout / ServerWriteTimeout / ServerIdleTimeout)
// and the expensive handlers (profile, trace, and the index's
// delta profiles) cap their `seconds` parameter at
// MaxProfileSeconds. The cap is what bounds the expensive work:
// a 30s CPU profile is the stdlib default and the longest
// profile this endpoint will run, so a request for
// ?seconds=3600 cannot keep the daemon profiling for an hour.
// The WriteTimeout does not cut a capped profile short —
// net/http/pprof extends the write deadline by WriteTimeout +
// seconds for profile/trace — so 60s of headroom over the 30s
// cap keeps normal pprof working with room to spare.
package debug

import (
	"context"
	"fmt"
	"math"
	"net"
	"net/http"
	"net/http/pprof"
	"strconv"
	"strings"
	"time"
)

// DefaultPprofPort is the conventional pprof port, used when the
// operator enables the endpoint without choosing a port (config
// debug.pprof_port 0 — see config.Config.DebugPprofPort).
const DefaultPprofPort = 6060

// LoopbackHost is the only interface the debug endpoint ever
// binds. It is a constant, not a config value: no configuration
// can make the endpoint listen on 0.0.0.0 or any other interface.
const LoopbackHost = "127.0.0.1"

// Server timeouts (F-A16-8). ReadTimeout bounds how long a
// client may take to send a request (pprof requests have no
// body, so 10s is generous); WriteTimeout bounds a single
// response write, and pprof's profile/trace handlers extend it
// by the profile duration, so a capped 30s profile gets a 90s
// deadline; IdleTimeout reaps idle keep-alive connections so a
// client cannot hold connections open indefinitely.
const (
	ServerReadTimeout  = 10 * time.Second
	ServerWriteTimeout = 60 * time.Second
	ServerIdleTimeout  = 60 * time.Second
)

// MaxProfileSeconds is the longest CPU profile / execution trace
// (or index delta profile) this endpoint will run. It equals
// the stdlib's default profile duration, so ordinary pprof use
// (including `go tool pprof .../profile?seconds=30`) is
// unaffected; only requests asking for longer are clamped.
const MaxProfileSeconds = 30

// capProfileSeconds wraps a pprof handler and clamps its
// effective `seconds` parameter to MaxProfileSeconds. A missing,
// invalid, zero, negative, or in-range value passes through
// untouched, so the stdlib defaults still apply (profile: 30s,
// trace: 1s); only a value above the cap is rewritten, to the
// cap. The request is cloned, so the caller's request is never
// mutated.
//
// The stdlib handlers read r.FormValue("seconds"), whose
// precedence is urlencoded POST/PUT/PATCH body, then query, then
// multipart body — so clamping the query alone let a form-body
// seconds=3600 bypass the cap entirely (pprofform644). The
// effective value (body first, else query) is therefore resolved
// here, clamped, written back as the sole query value, and the
// handler receives a clone with body and form caches stripped so
// FormValue can only see that clamped query; multipart fields
// likewise cannot inject a seconds. The wrapped profile/trace/
// index handlers need no body (Symbol, the one POST pprof
// handler, is unwrapped). NaN is dropped rather than passed
// through: it parses cleanly yet NaN > cap and the stdlib's
// sec <= 0 are both false, so neither the cap nor the stdlib
// default would apply. An empty form-body value (seconds= or a
// bare seconds key) is dropped the same way (pproffix651): body
// precedence means it overrides the query, so leaving the query
// in the stripped clone would resurrect an uncapped seconds the
// body had already shadowed; dropping it restores the stdlib
// default the empty body value produced before pprofform644.
func capProfileSeconds(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		effective, fromBody := r.URL.Query().Get("seconds"), false
		if r.Method == http.MethodPost || r.Method == http.MethodPut || r.Method == http.MethodPatch {
			r = r.Clone(r.Context()) // ParseForm mutates caches; keep caller's request intact
			// ParseForm is stdlib-bounded (10MB) and only reads
			// urlencoded bodies; other content types leave
			// PostForm empty and are stripped below regardless.
			_ = r.ParseForm()
			if vs := r.PostForm["seconds"]; len(vs) > 0 {
				effective, fromBody = vs[0], true
			}
		}
		clamped, drop := effective, false
		if v, err := strconv.ParseFloat(effective, 64); err == nil {
			switch {
			case math.IsNaN(v):
				drop = true
			case v > MaxProfileSeconds: // includes +Inf
				clamped = strconv.Itoa(MaxProfileSeconds)
			}
		}
		if !fromBody && !drop && clamped == effective && r.Body == nil {
			next(w, r) // plain GET innocent: untouched
			return
		}
		q := r.URL.Query()
		switch {
		case drop || (fromBody && effective == ""):
			q.Del("seconds")
		case effective != "":
			q.Set("seconds", clamped)
		}
		r2 := r.Clone(r.Context())
		u := *r.URL
		u.RawQuery = q.Encode()
		r2.URL = &u
		r2.Body = http.NoBody
		r2.ContentLength = 0
		r2.Form, r2.PostForm, r2.MultipartForm = nil, nil, nil
		r2.Header = r.Header.Clone()
		r2.Header.Del("Content-Type")
		next(w, r2)
	}
}

// Config is the debug endpoint's configuration.
type Config struct {
	Enabled bool
	// Port is the TCP port to listen on. 0 means "let the OS pick
	// an ephemeral loopback port" — the daemon resolves 0 to
	// DefaultPprofPort before calling Start, so a daemon always
	// listens on a known port; 0 is the test-friendly form.
	Port int
	// PollHealth, when non-nil, renders the Telegram getUpdates
	// poller's health snapshot (consecutive timeouts, rebuilds,
	// last completed poll) for GET /debug/poll-health. It is
	// nil when the daemon has no poller (or the caller does not
	// want the route): the route is then absent and the request
	// gets 404 like any other unknown path. The snapshot carries
	// counts and timestamps only — no token, no message content —
	// so serving it on the localhost-only endpoint is safe.
	PollHealth func() string
}

// Server is a running debug endpoint. Addr is the actual listen
// address (for example "127.0.0.1:6060"); it is loopback-only by
// construction.
type Server struct {
	Addr string
	srv  *http.Server
	ln   net.Listener
}

// guardLoopbackHost refuses any request whose Host header does
// not name this machine (dbghost1263, DNS-rebinding defence,
// mirroring controlui's guard). Binding 127.0.0.1 alone does not
// stop rebinding: an attacker hostname rebound to loopback makes
// the browser treat this endpoint as same-origin with the
// attacker page, so profiles would be readable cross-site. The
// refusal echoes no part of the supplied Host.
func guardLoopbackHost(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !isLoopbackHostHeader(r.Host) {
			http.Error(w, "forbidden: loopback only", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// isLoopbackHostHeader reports whether a Host header is exactly
// 127.0.0.1, localhost, or [::1], each with an optional numeric
// port in 1-65535. Empty, userinfo-shaped, suffix-spoofed
// (127.0.0.1.evil.example), trailing-junk bracket forms, and
// non-numeric or out-of-range ports are refused.
func isLoopbackHostHeader(host string) bool {
	h := host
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

// Start launches the debug endpoint. When !cfg.Enabled it returns
// (nil, nil): no listener is created and nothing listens. When
// enabled it binds LoopbackHost:cfg.Port (0 = ephemeral) and
// serves only the standard net/http/pprof handlers. An out-of
// range port or a bind failure (for example, the port is already
// in use) returns an error and leaves nothing listening.
func Start(cfg Config) (*Server, error) {
	if !cfg.Enabled {
		return nil, nil
	}
	if cfg.Port < 0 || cfg.Port > 65535 {
		return nil, fmt.Errorf("debug: port %d is out of range (0-65535)", cfg.Port)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/debug/pprof/", capProfileSeconds(pprof.Index))
	mux.HandleFunc("/debug/pprof/cmdline", pprof.Cmdline)
	mux.HandleFunc("/debug/pprof/profile", capProfileSeconds(pprof.Profile))
	mux.HandleFunc("/debug/pprof/symbol", pprof.Symbol)
	mux.HandleFunc("/debug/pprof/trace", capProfileSeconds(pprof.Trace))
	mux.HandleFunc("/debug/pprof", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/debug/pprof/", http.StatusFound)
	})
	if cfg.PollHealth != nil {
		mux.HandleFunc("/debug/poll-health", func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodGet {
				http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
				return
			}
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			fmt.Fprintln(w, cfg.PollHealth())
		})
	}
	ln, err := net.Listen("tcp", net.JoinHostPort(LoopbackHost, strconv.Itoa(cfg.Port)))
	if err != nil {
		return nil, fmt.Errorf("debug: listen %s:%d: %w", LoopbackHost, cfg.Port, err)
	}
	srv := &http.Server{
		Handler:           guardLoopbackHost(mux),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       ServerReadTimeout,
		WriteTimeout:      ServerWriteTimeout,
		IdleTimeout:       ServerIdleTimeout,
	}
	s := &Server{Addr: ln.Addr().String(), srv: srv, ln: ln}
	go func() {
		// Serve returns http.ErrServerClosed on Close; any other
		// error means the listener died, and there is nothing to
		// do about it here — the daemon keeps polling.
		_ = srv.Serve(ln)
	}()
	return s, nil
}

// Close shuts the endpoint down, waiting up to 5s for in-flight
// pprof requests to finish. It is safe to call on a nil *Server,
// and safe to call more than once. After Close returns, nothing
// listens on the address anymore.
func (s *Server) Close() error {
	if s == nil || s.srv == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	err := s.srv.Shutdown(ctx)
	// Shutdown closes the listener once Serve is running, but if
	// Close races the Serve goroutine's start the listener may
	// never have been registered with the server — close it
	// directly so no socket is left behind either way. Closing
	// an already-closed listener is an error we ignore.
	if s.ln != nil {
		_ = s.ln.Close()
	}
	if err != nil {
		_ = s.srv.Close()
		return err
	}
	return nil
}
