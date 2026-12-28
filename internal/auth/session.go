package auth

import (
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"sync"
	"time"

	"github.com/Jarcem/S.E.A.N/internal/domain"
)

// Session token constants. Session tokens are opaque bearer values; the store
// keeps them in process memory only (no Redis / session table, per the Web
// terminal runtime design §5.1).
const (
	SessionTokenPrefix = "sean_sess_"
	SessionTokenBytes  = 32
	DefaultSessionTTL  = 24 * time.Hour
)

// GenerateRandomToken returns nBytes of crypto/rand encoded as unpadded
// base64url (URL- and cookie-safe).
func GenerateRandomToken(nBytes int) (string, error) {
	if nBytes <= 0 {
		return "", errors.New("auth: random token size must be positive")
	}
	b := make([]byte, nBytes)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("auth: generate random token: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// GenerateSessionToken returns a random session token: "sean_sess_" followed by
// the unpadded base64url encoding of 32 crypto/rand bytes.
func GenerateSessionToken() (string, error) {
	return GenerateSessionTokenWithRand(rand.Reader)
}

// GenerateSessionTokenWithRand is GenerateSessionToken with an explicit
// randomness source (for deterministic tests); pass nil to use crypto/rand.
func GenerateSessionTokenWithRand(r io.Reader) (string, error) {
	if r == nil {
		r = rand.Reader
	}
	b := make([]byte, SessionTokenBytes)
	if _, err := io.ReadFull(r, b); err != nil {
		return "", fmt.Errorf("auth: generate session token: %w", err)
	}
	return SessionTokenPrefix + base64.RawURLEncoding.EncodeToString(b), nil
}

// Session is one in-memory Web terminal login session.
type Session struct {
	Token     string
	Principal Principal
	CreatedAt time.Time
	ExpiresAt time.Time
}

// Expired reports whether the session is no longer valid at now.
func (s Session) Expired(now time.Time) bool {
	return !now.Before(s.ExpiresAt)
}

// SessionStore is a concurrency-safe in-memory session store. Sessions have an
// absolute TTL from creation; the zero value is not usable, use
// NewSessionStore. The store does not call the database and does not check
// API key status: when a key is revoked, call RevokeSubject / RevokeAPIKey so
// its Web sessions end immediately.
type SessionStore struct {
	mu       sync.RWMutex
	ttl      time.Duration
	now      func() time.Time
	sessions map[string]Session
}

// NewSessionStore creates a session store with the given absolute session TTL.
// A non-positive ttl selects DefaultSessionTTL.
func NewSessionStore(ttl time.Duration) *SessionStore {
	if ttl <= 0 {
		ttl = DefaultSessionTTL
	}
	return &SessionStore{ttl: ttl, now: time.Now, sessions: make(map[string]Session)}
}

func (s *SessionStore) nowValue() time.Time {
	if s.now != nil {
		return s.now()
	}
	return time.Now()
}

func clonePrincipal(p Principal) Principal {
	if p.Scopes != nil {
		p.Scopes = append(ScopeSet(nil), p.Scopes...)
	}
	if p.Bindings != nil {
		p.Bindings = append([]domain.RoleBinding(nil), p.Bindings...)
	}
	if p.ExpiresAt != nil {
		t := *p.ExpiresAt
		p.ExpiresAt = &t
	}
	return p
}

// Create issues a new random session token for p and stores the session for
// the store TTL. The returned session and the stored copy do not share slices.
func (s *SessionStore) Create(p Principal) (Session, error) {
	token, err := GenerateSessionToken()
	if err != nil {
		return Session{}, err
	}
	now := s.nowValue()
	sess := Session{
		Token:     token,
		Principal: clonePrincipal(p),
		CreatedAt: now.UTC(),
		ExpiresAt: now.Add(s.ttl).UTC(),
	}
	s.mu.Lock()
	if s.sessions == nil {
		s.sessions = make(map[string]Session)
	}
	s.sessions[token] = sess
	s.mu.Unlock()
	return sess, nil
}

// Get looks up a session token. Missing and expired tokens return (zero, false);
// an expired session is removed eagerly. The returned principal is a copy.
func (s *SessionStore) Get(token string) (Session, bool) {
	if token == "" {
		return Session{}, false
	}
	s.mu.RLock()
	sess, ok := s.sessions[token]
	s.mu.RUnlock()
	if !ok {
		return Session{}, false
	}
	if sess.Expired(s.nowValue()) {
		s.mu.Lock()
		if cur, exists := s.sessions[token]; exists && cur.ExpiresAt.Equal(sess.ExpiresAt) {
			delete(s.sessions, token)
		}
		s.mu.Unlock()
		return Session{}, false
	}
	sess.Principal = clonePrincipal(sess.Principal)
	return sess, true
}

// Delete removes one session token. It reports whether the token existed.
func (s *SessionStore) Delete(token string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.sessions[token]; !ok {
		return false
	}
	delete(s.sessions, token)
	return true
}

// RevokeSubject removes every session whose principal has the given Casbin
// subject (for example "key:key_abc"). It returns the number removed.
func (s *SessionStore) RevokeSubject(subject string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	removed := 0
	for token, sess := range s.sessions {
		if sess.Principal.Subject() == subject {
			delete(s.sessions, token)
			removed++
		}
	}
	return removed
}

// RevokeAPIKey removes every session created for the API key id.
func (s *SessionStore) RevokeAPIKey(id string) int {
	return s.RevokeSubject(APIKeySubject(id))
}

// PurgeExpired removes all expired sessions and returns the number removed.
func (s *SessionStore) PurgeExpired() int {
	now := s.nowValue()
	s.mu.Lock()
	defer s.mu.Unlock()
	removed := 0
	for token, sess := range s.sessions {
		if sess.Expired(now) {
			delete(s.sessions, token)
			removed++
		}
	}
	return removed
}

// Len returns the number of stored sessions, including expired ones not yet
// purged. Call PurgeExpired first if only live sessions should be counted.
func (s *SessionStore) Len() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return len(s.sessions)
}

// ExportSessions returns deep copies of all unexpired sessions. It is used
// only for the in-process self-restart handoff: the caller must write the
// result to a private, short-lived file and the next process imports it.
func (s *SessionStore) ExportSessions() []Session {
	now := s.nowValue()
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]Session, 0, len(s.sessions))
	for _, sess := range s.sessions {
		if sess.Token == "" || sess.Expired(now) {
			continue
		}
		sess.Principal = clonePrincipal(sess.Principal)
		out = append(out, sess)
	}
	return out
}

// ImportSessions merges sessions from a restart handoff. Expired or malformed
// sessions are skipped, and an existing token is never overwritten. It returns
// the number of sessions added.
func (s *SessionStore) ImportSessions(sessions []Session) int {
	now := s.nowValue()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.sessions == nil {
		s.sessions = make(map[string]Session)
	}
	added := 0
	for _, sess := range sessions {
		if sess.Token == "" || sess.Expired(now) {
			continue
		}
		if _, exists := s.sessions[sess.Token]; exists {
			continue
		}
		sess.Principal = clonePrincipal(sess.Principal)
		s.sessions[sess.Token] = sess
		added++
	}
	return added
}
