package api

import (
	"net/http"
	"sync"
	"time"

	"github.com/Jarcem/SEAN/internal/auth"
)

// keyLimiter enforces the per-API-key input budget (M1.1-A R-06): a token
// bucket (QPS/burst) plus a maximum number of in-flight requests. It is shared
// by the authenticated HTTP API (authHandler) and the MCP endpoint
// (withPrincipal) so one key has one budget across both transports, while
// different keys never share a bucket or concurrency counter.
//
// Rejected requests do not consume a token. A concurrency slot is held only
// for the duration of the handler and is always released by the returned
// release function (deferred by the caller).
type keyLimiter struct {
	mu            sync.Mutex
	qps           float64
	burst         float64
	maxConcurrent int
	buckets       map[string]*keyBucket
}

type keyBucket struct {
	tokens   float64
	last     time.Time
	inflight int
}

// newKeyLimiter builds a limiter. Non-positive values fall back to safe
// defaults so a zero-value config can never disable the protection.
func newKeyLimiter(qps, burst, maxConcurrent int) *keyLimiter {
	if qps <= 0 {
		qps = 1
	}
	if burst <= 0 {
		burst = 1
	}
	if maxConcurrent <= 0 {
		maxConcurrent = 1
	}
	return &keyLimiter{
		qps:           float64(qps),
		burst:         float64(burst),
		maxConcurrent: maxConcurrent,
		buckets:       map[string]*keyBucket{},
	}
}

// acquire tries to reserve one token and one concurrency slot for key at now.
// It returns a release function on success (never nil) or a human-readable
// reason on rejection. The release function is idempotent.
func (l *keyLimiter) acquire(key string, now time.Time) (release func(), ok bool, reason string) {
	if l == nil {
		return func() {}, true, ""
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	b := l.buckets[key]
	if b == nil {
		b = &keyBucket{tokens: l.burst, last: now}
		l.buckets[key] = b
	}
	if now.After(b.last) {
		b.tokens += now.Sub(b.last).Seconds() * l.qps
		if b.tokens > l.burst {
			b.tokens = l.burst
		}
		b.last = now
	}
	if b.inflight >= l.maxConcurrent {
		return nil, false, "too many concurrent requests for this API key"
	}
	if b.tokens < 1 {
		return nil, false, "rate limit exceeded for this API key"
	}
	b.tokens--
	b.inflight++
	var once sync.Once
	release = func() {
		once.Do(func() {
			l.mu.Lock()
			defer l.mu.Unlock()
			if b.inflight > 0 {
				b.inflight--
			}
		})
	}
	return release, true, ""
}

// principalLimiterKey returns the per-key bucket identity: the API key ID when
// present, otherwise the principal subject (e.g. a session user).
func principalLimiterKey(p auth.Principal) string {
	if id := p.ID; id != "" {
		return id
	}
	return p.Subject()
}

// acquireKeySlot enforces the server's per-key budget for p. On rejection it
// writes the 429 E4291 response and returns ok=false.
func (s *Server) acquireKeySlot(w http.ResponseWriter, p auth.Principal) (release func(), ok bool) {
	if s.keyLimiter == nil {
		return func() {}, true
	}
	release, ok, reason := s.keyLimiter.acquire(principalLimiterKey(p), time.Now())
	if !ok {
		writeError(w, tooManyRequests(reason))
		return nil, false
	}
	return release, true
}
