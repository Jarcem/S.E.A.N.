package service

import (
	"sync"
	"time"
)

// sessionLease is an in-process per-session lock that serializes distillation for
// one session and expires stale holders after the configured lease (R-09).
type sessionLease struct {
	mu   sync.Mutex
	held map[string]time.Time
}

func (l *sessionLease) acquire(sessionID string, ttl time.Duration) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := time.Now()
	if l.held == nil {
		l.held = map[string]time.Time{}
	}
	if exp, ok := l.held[sessionID]; ok && now.Before(exp) {
		return false
	}
	l.held[sessionID] = now.Add(ttl)
	return true
}

func (l *sessionLease) release(sessionID string) {
	l.mu.Lock()
	if l.held != nil {
		delete(l.held, sessionID)
	}
	l.mu.Unlock()
}
