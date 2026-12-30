package api

import (
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
)

// Agent HTTP rate limits: dedicated fixed-window per-IP budgets (E4291/429)
// for the agent search, recall and wiki-hint entrypoints. They are independent
// per endpoint, and /api/agent/selftest and /api/agent/turn are deliberately
// not rate-limited. Documented here as the single source of truth.
const (
	AgentSearchRateLimitPerMinute   = 120
	AgentRecallRateLimitPerMinute   = 120
	AgentWikiHintRateLimitPerMinute = 240
	AgentRateLimitWindow            = time.Minute
)

// ipLimiter is a minimal fixed-window per-IP rate limiter used to protect the
// most sensitive endpoints (login, import, agent HTTP entrypoints and the
// shared admin budget).
type ipLimiter struct {
	mu     sync.Mutex
	max    int
	window time.Duration
	hits   map[string]ipHit
}

type ipHit struct {
	count int
	reset time.Time
}

func newIPLimiter(window time.Duration, max int) *ipLimiter {
	return &ipLimiter{max: max, window: window, hits: map[string]ipHit{}}
}

func (l *ipLimiter) allow(ip string, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	h := l.hits[ip]
	if now.After(h.reset) {
		h = ipHit{reset: now.Add(l.window)}
	}
	if h.count >= l.max {
		return false
	}
	h.count++
	l.hits[ip] = h
	return true
}

// remoteIP extracts the IP literal from RemoteAddr ("host:port" or bare host).
func remoteIP(addr string) string {
	addr = strings.TrimSpace(addr)
	if host, _, err := net.SplitHostPort(addr); err == nil {
		return host
	}
	return addr
}

// parseForwardedIP validates one forwarding-header value. Only a bare IP
// literal is accepted; host:port values are rejected so callers cannot smuggle
// ports or hostnames through the proxy headers.
func parseForwardedIP(raw string) string {
	ip := net.ParseIP(strings.TrimSpace(raw))
	if ip == nil {
		return ""
	}
	return ip.String()
}

// firstValidForwardedIP returns the first valid IP in a comma-separated
// X-Forwarded-For value (the first hop), skipping malformed entries.
func firstValidForwardedIP(header string) string {
	for _, part := range strings.Split(header, ",") {
		if ip := parseForwardedIP(part); ip != "" {
			return ip
		}
	}
	return ""
}

// clientIP returns the effective client IP for r. With SEAN_TRUST_PROXY=false
// (the default) forwarding headers are ignored and RemoteAddr is authoritative.
// With SEAN_TRUST_PROXY=true the first valid IP in X-Forwarded-For is used,
// then X-Real-IP, falling back to RemoteAddr when neither carries a valid IP.
//
// The result feeds login/import/agent/admin rate limits and the audit IP of
// the entrypoints that record one.
func (s *Server) clientIP(r *http.Request) string {
	if r == nil {
		return ""
	}
	if s != nil && s.Cfg.TrustProxy {
		if ip := firstValidForwardedIP(r.Header.Get("X-Forwarded-For")); ip != "" {
			return ip
		}
		if ip := parseForwardedIP(r.Header.Get("X-Real-IP")); ip != "" {
			return ip
		}
	}
	return remoteIP(r.RemoteAddr)
}

// rateLimit wraps next with a per-IP fixed-window limiter. Each call creates a
// fresh limiter so distinct endpoints get independent budgets. The client IP
// honors SEAN_TRUST_PROXY through s.clientIP.
func (s *Server) rateLimit(limit int, window time.Duration, next http.HandlerFunc) http.HandlerFunc {
	return s.withIPLimiter(newIPLimiter(window, limit), next)
}

// withIPLimiter wraps next with an existing shared limiter (used for the
// admin per-IP budget shared across every admin endpoint).
func (s *Server) withIPLimiter(l *ipLimiter, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !l.allow(s.clientIP(r), time.Now()) {
			writeError(w, tooManyRequests("rate limit exceeded"))
			return
		}
		next(w, r)
	}
}

// loginFailureGuard tracks failed admin-login attempts per IP and locks the IP
// for a cooling-off period after too many failures (M1.1-A R-06). Failures are
// counted inside a window equal to the lock duration; a successful login clears
// the counter. The threshold failure itself still returns the normal 401; the
// lock takes effect for subsequent attempts, which receive 429 E4291.
type loginFailureGuard struct {
	mu          sync.Mutex
	maxFailures int
	lockFor     time.Duration
	state       map[string]*loginFailureState
}

type loginFailureState struct {
	failures    []time.Time
	lockedUntil time.Time
}

func newLoginFailureGuard(maxFailures int, lockFor time.Duration) *loginFailureGuard {
	if maxFailures <= 0 {
		maxFailures = 5
	}
	if lockFor <= 0 {
		lockFor = 15 * time.Minute
	}
	return &loginFailureGuard{maxFailures: maxFailures, lockFor: lockFor, state: map[string]*loginFailureState{}}
}

// locked reports whether ip is currently locked and, if so, how long remains.
// An expired lock clears the IP's failure state.
func (g *loginFailureGuard) locked(ip string, now time.Time) (time.Duration, bool) {
	if g == nil {
		return 0, false
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	st := g.state[ip]
	if st == nil || st.lockedUntil.IsZero() {
		return 0, false
	}
	if now.Before(st.lockedUntil) {
		return st.lockedUntil.Sub(now), true
	}
	delete(g.state, ip)
	return 0, false
}

// recordFailure records one failed login for ip and reports whether this
// failure engaged the lock.
func (g *loginFailureGuard) recordFailure(ip string, now time.Time) bool {
	if g == nil {
		return false
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	st := g.state[ip]
	if st == nil {
		st = &loginFailureState{}
		g.state[ip] = st
	}
	cutoff := now.Add(-g.lockFor)
	kept := st.failures[:0]
	for _, t := range st.failures {
		if t.After(cutoff) {
			kept = append(kept, t)
		}
	}
	st.failures = append(kept, now)
	if len(st.failures) >= g.maxFailures {
		st.lockedUntil = now.Add(g.lockFor)
		st.failures = nil
		return true
	}
	return false
}

// reset clears failures and any active lock for ip after a successful login.
func (g *loginFailureGuard) reset(ip string) {
	if g == nil {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	delete(g.state, ip)
}
