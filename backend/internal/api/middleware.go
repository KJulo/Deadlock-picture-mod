package api

import (
	"crypto/rand"
	"encoding/hex"
	"math"
	"net"
	"net/http"
	"net/netip"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// statusRecorder remembers the status code and size a handler wrote, for the access log.
type statusRecorder struct {
	http.ResponseWriter
	status int
	bytes  int
}

func (r *statusRecorder) WriteHeader(code int) {
	if r.status == 0 {
		r.status = code
	}
	r.ResponseWriter.WriteHeader(code)
}

func (r *statusRecorder) Write(b []byte) (int, error) {
	if r.status == 0 {
		r.status = http.StatusOK
	}
	n, err := r.ResponseWriter.Write(b)
	r.bytes += n
	return n, err
}

// Unwrap lets http.ResponseController reach the real writer.
func (r *statusRecorder) Unwrap() http.ResponseWriter { return r.ResponseWriter }

func requestID() string {
	var b [8]byte
	rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

// logger writes one structured line per request. It never logs bodies (user photos).
func (s *Server) logger(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		id := requestID()
		w.Header().Set("X-Request-Id", id)
		rec := &statusRecorder{ResponseWriter: w}
		next.ServeHTTP(rec, r)
		s.cfg.Logger.InfoContext(r.Context(), "request",
			"id", id, "method", r.Method, "path", r.URL.Path, "status", rec.status,
			"bytes", rec.bytes, "ms", time.Since(start).Milliseconds())
	})
}

// recoverer turns a panic in a handler into a 500 instead of killing the whole server.
func (s *Server) recoverer(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if v := recover(); v != nil {
				if v == http.ErrAbortHandler {
					panic(v) // the client went away; let net/http handle it
				}
				s.cfg.Logger.ErrorContext(r.Context(), "panic", "value", v, "stack", string(debug.Stack()))
				writeError(w, &apiError{http.StatusInternalServerError, "internal", "internal error"})
			}
		}()
		next.ServeHTTP(w, r)
	})
}

// cors lets the frontend (another origin, e.g. https://catmod.pages.dev) call the API from the
// browser. Preflight OPTIONS requests are answered here.
func (s *Server) cors(next http.Handler) http.Handler {
	anyOrigin := slices.Contains(s.cfg.AllowedOrigins, "*")
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// On every response, also those without CORS headers: otherwise a browser that cached one of
		// them (/api/mesh opened directly) would reuse it for the site, and block it.
		w.Header().Add("Vary", "Origin")
		origin := r.Header.Get("Origin")
		allowed := origin != "" && (anyOrigin || slices.Contains(s.cfg.AllowedOrigins, origin))
		if allowed {
			h := w.Header()
			h.Set("Access-Control-Allow-Origin", origin)
			h.Set("Access-Control-Expose-Headers", "Content-Disposition, X-Request-Id, Retry-After")
		}
		if r.Method == http.MethodOptions && r.Header.Get("Access-Control-Request-Method") != "" {
			if allowed {
				w.Header().Set("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
				w.Header().Set("Access-Control-Allow-Headers", "Content-Type")
				w.Header().Set("Access-Control-Max-Age", "86400")
			}
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		// The API serves only JSON and binaries: nothing may run, embed or frame it.
		h.Set("Content-Security-Policy", "default-src 'none'; frame-ancestors 'none'; sandbox")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Strict-Transport-Security", "max-age=31536000")
		h.Set("Cross-Origin-Opener-Policy", "same-origin")
		next.ServeHTTP(w, r)
	})
}

const (
	rateLimitStaleAfter      = 2 * time.Minute
	rateLimitMaxEntries      = 10_000
	rateLimitCleanupThrottle = time.Second
)

type ipBucket struct {
	tokens   float64
	lastSeen time.Time
}

// ipLimiter is an in-memory per-IP token bucket with lazy stale-entry eviction and a hard entry cap.
type ipLimiter struct {
	mu          sync.Mutex
	rate        float64 // tokens per second
	burst       float64 // bucket capacity (full bucket on first seen)
	staleAfter  time.Duration
	maxEntries  int
	lastCleanup time.Time
	buckets     map[string]*ipBucket
	now         func() time.Time
}

func newIPLimiter(rpm int) *ipLimiter {
	now := time.Now
	return &ipLimiter{
		rate:        float64(rpm) / 60.0,
		burst:       float64(rpm),
		staleAfter:  rateLimitStaleAfter,
		maxEntries:  rateLimitMaxEntries,
		lastCleanup: now(),
		buckets:     make(map[string]*ipBucket),
		now:         now,
	}
}

func (l *ipLimiter) allow(ip string) (bool, int) {
	l.mu.Lock()
	defer l.mu.Unlock()

	now := l.now()
	if now.Sub(l.lastCleanup) >= l.staleAfter {
		l.cleanupLocked(now)
	}
	b, ok := l.buckets[ip]
	if !ok {
		if len(l.buckets) >= l.maxEntries {
			if now.Sub(l.lastCleanup) >= rateLimitCleanupThrottle {
				l.cleanupLocked(now)
			}
			if len(l.buckets) >= l.maxEntries {
				l.evictOldestLocked()
			}
		}
		b = &ipBucket{tokens: l.burst, lastSeen: now}
		l.buckets[ip] = b
	} else {
		if elapsed := now.Sub(b.lastSeen).Seconds(); elapsed > 0 {
			b.tokens = math.Min(l.burst, b.tokens+elapsed*l.rate)
		}
		if now.After(b.lastSeen) {
			b.lastSeen = now
		}
	}
	if b.tokens >= 1 {
		b.tokens -= 1
		return true, 0
	}
	retry := int(math.Ceil((1 - b.tokens) / l.rate))
	if retry < 1 {
		retry = 1
	}
	return false, retry
}

func (l *ipLimiter) cleanupLocked(now time.Time) {
	for ip, b := range l.buckets {
		if now.Sub(b.lastSeen) >= l.staleAfter {
			delete(l.buckets, ip)
		}
	}
	l.lastCleanup = now
}

func (l *ipLimiter) evictOldestLocked() {
	var oldestIP string
	var oldestTime time.Time
	first := true
	for ip, b := range l.buckets {
		if first || b.lastSeen.Before(oldestTime) {
			oldestIP = ip
			oldestTime = b.lastSeen
			first = false
		}
	}
	if !first {
		delete(l.buckets, oldestIP)
	}
}

// clientIP returns the rate-limit key of the client.
//
// trustedHops says how many proxies in front of the server append to X-Forwarded-For:
//   - 1 (Cloud Run reached on its run.app URL): Google's front end appends the real client IP as the
//     rightmost entry, so that entry is the only one the client cannot forge.
//   - 2 (an external HTTPS load balancer in front of Cloud Run): the client IP is second from the right.
//   - 0 or less: X-Forwarded-For is ignored (server exposed directly); RemoteAddr is used.
//
// Only the entry at the trusted position is used: entries further left are client-supplied and
// would let anyone pick their own bucket. IPv6 addresses are keyed by their /64 prefix, because a
// single subscriber usually owns a whole /64 and could otherwise rotate addresses for free buckets.
func clientIP(r *http.Request, trustedHops int) string {
	if trustedHops > 0 {
		var entries []string
		for _, v := range r.Header.Values("X-Forwarded-For") {
			for _, e := range strings.Split(v, ",") {
				if e = strings.TrimSpace(e); e != "" {
					entries = append(entries, e)
				}
			}
		}
		if len(entries) >= trustedHops {
			if addr, ok := parseAddr(entries[len(entries)-trustedHops]); ok {
				return ipKey(addr)
			}
		}
	}
	if addr, ok := parseAddr(r.RemoteAddr); ok {
		return ipKey(addr)
	}
	return strings.TrimSpace(r.RemoteAddr)
}

// parseAddr accepts "ip" or "ip:port" / "[ipv6]:port".
func parseAddr(s string) (netip.Addr, bool) {
	s = strings.TrimSpace(s)
	if addr, err := netip.ParseAddr(s); err == nil {
		return addr.Unmap().WithZone(""), true
	}
	if host, _, err := net.SplitHostPort(s); err == nil {
		if addr, err := netip.ParseAddr(host); err == nil {
			return addr.Unmap().WithZone(""), true
		}
	}
	return netip.Addr{}, false
}

// ipKey is an IPv4 address as is, or the /64 network of an IPv6 address.
func ipKey(addr netip.Addr) string {
	if addr.Is6() {
		if p, err := addr.Prefix(64); err == nil {
			return p.String()
		}
	}
	return addr.String()
}

// rateLimit enforces per-IP rate limits on the endpoints that cost CPU or egress: POST /api/texture,
// POST /api/build and GET /api/mesh (~100 KB gzipped per call, uncached for the medallions).
// /healthz, /api/defaults and OPTIONS preflights are exempt.
func (s *Server) rateLimit(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var lim *ipLimiter
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/texture":
			lim = s.textureLimiter
		case r.Method == http.MethodPost && r.URL.Path == "/api/build":
			lim = s.buildLimiter
		case (r.Method == http.MethodGet || r.Method == http.MethodHead) && r.URL.Path == "/api/mesh":
			lim = s.meshLimiter
		}
		if lim != nil {
			if ok, retryAfter := lim.allow(clientIP(r, s.cfg.TrustedProxyHops)); !ok {
				w.Header().Set("Retry-After", strconv.Itoa(retryAfter))
				writeError(w, &apiError{http.StatusTooManyRequests, "rate_limited", "too many requests, try again in a few seconds"})
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}
