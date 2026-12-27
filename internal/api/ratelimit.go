package api

import (
	"net"
	"net/http"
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
// most sensitive endpoints (login and import) and the agent HTTP entrypoints.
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

func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

// rateLimit wraps next with a per-IP fixed-window limiter. Each call creates a
// fresh limiter so distinct endpoints get independent budgets.
func rateLimit(limit int, window time.Duration, next http.HandlerFunc) http.HandlerFunc {
	l := newIPLimiter(window, limit)
	return func(w http.ResponseWriter, r *http.Request) {
		if !l.allow(clientIP(r), time.Now()) {
			writeError(w, &apiError{Status: http.StatusTooManyRequests, Code: "E4291", Message: "rate limit exceeded"})
			return
		}
		next(w, r)
	}
}
