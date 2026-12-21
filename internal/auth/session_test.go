package auth

import (
	"bytes"
	"encoding/base64"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestGenerateRandomToken(t *testing.T) {
	tok, err := GenerateRandomToken(16)
	if err != nil {
		t.Fatalf("GenerateRandomToken: %v", err)
	}
	if len(tok) != 22 {
		t.Fatalf("token length = %d, want 22", len(tok))
	}
	decoded, err := base64.RawURLEncoding.DecodeString(tok)
	if err != nil || len(decoded) != 16 {
		t.Fatalf("token decodes to %d bytes (err=%v), want 16", len(decoded), err)
	}
	if strings.ContainsAny(tok, "=+/") {
		t.Fatalf("token %q must be unpadded base64url", tok)
	}
	other, err := GenerateRandomToken(16)
	if err != nil {
		t.Fatalf("GenerateRandomToken: %v", err)
	}
	if tok == other {
		t.Fatal("two random tokens must differ")
	}
	for _, n := range []int{0, -1, -100} {
		if _, err := GenerateRandomToken(n); err == nil {
			t.Errorf("GenerateRandomToken(%d) must fail", n)
		}
	}
}

func TestGenerateSessionToken(t *testing.T) {
	tok, err := GenerateSessionToken()
	if err != nil {
		t.Fatalf("GenerateSessionToken: %v", err)
	}
	if !strings.HasPrefix(tok, SessionTokenPrefix) {
		t.Fatalf("token %q must start with %q", tok, SessionTokenPrefix)
	}
	rest := strings.TrimPrefix(tok, SessionTokenPrefix)
	if len(rest) != 43 {
		t.Fatalf("random part length = %d, want 43", len(rest))
	}
	decoded, err := base64.RawURLEncoding.DecodeString(rest)
	if err != nil || len(decoded) != SessionTokenBytes {
		t.Fatalf("random part decodes to %d bytes (err=%v), want %d", len(decoded), err, SessionTokenBytes)
	}
	other, err := GenerateSessionToken()
	if err != nil {
		t.Fatalf("GenerateSessionToken: %v", err)
	}
	if tok == other {
		t.Fatal("two session tokens must differ")
	}

	zeros := make([]byte, SessionTokenBytes)
	det, err := GenerateSessionTokenWithRand(bytes.NewReader(zeros))
	if err != nil {
		t.Fatalf("GenerateSessionTokenWithRand: %v", err)
	}
	want := SessionTokenPrefix + base64.RawURLEncoding.EncodeToString(zeros)
	if det != want {
		t.Fatalf("deterministic session token = %q, want %q", det, want)
	}
	if _, err := GenerateSessionTokenWithRand(bytes.NewReader(zeros[:4])); err == nil {
		t.Fatal("short randomness source must fail")
	}
}

func TestSessionExpired(t *testing.T) {
	now := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	s := Session{CreatedAt: now, ExpiresAt: now.Add(time.Minute)}
	if s.Expired(now) {
		t.Error("session must not be expired at creation time")
	}
	if s.Expired(now.Add(time.Minute - time.Nanosecond)) {
		t.Error("session must be valid just before ExpiresAt")
	}
	if !s.Expired(now.Add(time.Minute)) {
		t.Error("session must be expired exactly at ExpiresAt")
	}
	if !s.Expired(now.Add(2 * time.Minute)) {
		t.Error("session must be expired after ExpiresAt")
	}
}

func testPrincipal(id, role string, scopes ...string) Principal {
	return Principal{
		Kind:        ActorTypeAPIKey,
		ID:          id,
		Name:        "test-" + id,
		Role:        role,
		ACLPolicyID: "acl_5",
		Scopes:      NewScopeSet(scopes),
		Status:      KeyStatusActive,
	}
}

func TestSessionStoreLifecycle(t *testing.T) {
	now := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	st := NewSessionStore(time.Hour)
	st.now = func() time.Time { return now }
	p := testPrincipal("key_abc", RoleAdmin, "search_knowledge")
	sess, err := st.Create(p)
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if !strings.HasPrefix(sess.Token, SessionTokenPrefix) {
		t.Fatalf("session token %q lacks the session prefix", sess.Token)
	}
	if !sess.CreatedAt.Equal(now) || !sess.ExpiresAt.Equal(now.Add(time.Hour)) {
		t.Fatalf("session timestamps = %v .. %v", sess.CreatedAt, sess.ExpiresAt)
	}
	if !reflect.DeepEqual(sess.Principal, p) {
		t.Fatalf("session principal = %+v, want %+v", sess.Principal, p)
	}
	if got := st.Len(); got != 1 {
		t.Fatalf("Len() = %d, want 1", got)
	}

	got, ok := st.Get(sess.Token)
	if !ok {
		t.Fatal("Get(created token) = false")
	}
	if !reflect.DeepEqual(got.Principal, p) {
		t.Fatalf("Get principal = %+v, want %+v", got.Principal, p)
	}
	// The returned session is a copy: mutating it must not affect the store.
	got.Principal.Scopes[0] = "tampered"
	again, ok := st.Get(sess.Token)
	if !ok || again.Principal.Scopes[0] != "search_knowledge" {
		t.Fatalf("stored session was mutated through Get result: %+v", again.Principal.Scopes)
	}

	// Valid until just before expiry.
	now = now.Add(time.Hour - time.Nanosecond)
	if _, ok := st.Get(sess.Token); !ok {
		t.Fatal("session must remain valid before ExpiresAt")
	}
	// Expired at the boundary; Get removes it eagerly.
	now = now.Add(time.Nanosecond)
	if _, ok := st.Get(sess.Token); ok {
		t.Fatal("expired session must not be returned")
	}
	if got := st.Len(); got != 0 {
		t.Fatalf("Len() after expired Get = %d, want 0", got)
	}

	if _, ok := st.Get(""); ok {
		t.Fatal("Get(empty token) must be false")
	}
	if _, ok := st.Get("sean_sess_missing"); ok {
		t.Fatal("Get(unknown token) must be false")
	}
	if st.Delete("missing") {
		t.Fatal("Delete(missing) must be false")
	}
}

func TestSessionStoreRevokeAndPurge(t *testing.T) {
	now := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	st := NewSessionStore(30 * time.Minute)
	st.now = func() time.Time { return now }

	s1, err := st.Create(testPrincipal("key_a", RoleAdmin))
	if err != nil {
		t.Fatalf("Create(s1): %v", err)
	}
	s2, err := st.Create(testPrincipal("key_a", RoleAdmin))
	if err != nil {
		t.Fatalf("Create(s2): %v", err)
	}
	s3, err := st.Create(testPrincipal("key_b", RoleWebUser))
	if err != nil {
		t.Fatalf("Create(s3): %v", err)
	}
	if s1.Token == s2.Token || s2.Token == s3.Token {
		t.Fatal("each Create must issue a distinct token")
	}
	if !st.Delete(s1.Token) {
		fatalString := "Delete(existing) must return true"
		t.Fatal(fatalString)
	}
	if st.Delete(s1.Token) {
		t.Fatal("Delete twice must return false")
	}
	if got := st.RevokeSubject(APIKeySubject("key_a")); got != 1 {
		t.Fatalf("RevokeSubject(key_a) = %d, want 1", got)
	}
	if _, ok := st.Get(s2.Token); ok {
		t.Fatal("revoked session must no longer be returned")
	}
	if _, ok := st.Get(s3.Token); !ok {
		t.Fatal("sessions of other subjects must survive")
	}
	if got := st.RevokeAPIKey("key_b"); got != 1 {
		t.Fatalf("RevokeAPIKey(key_b) = %d, want 1", got)
	}
	if got := st.Len(); got != 0 {
		t.Fatalf("Len() after revokes = %d, want 0", got)
	}

	// PurgeExpired removes only expired sessions.
	if _, err := st.Create(testPrincipal("key_c", RoleWebUser)); err != nil {
		t.Fatalf("Create: %v", err)
	}
	if _, err := st.Create(testPrincipal("key_d", RoleWebUser)); err != nil {
		t.Fatalf("Create: %v", err)
	}
	now = now.Add(30 * time.Minute)
	if _, err := st.Create(testPrincipal("key_e", RoleWebUser)); err != nil {
		t.Fatalf("Create: %v", err)
	}
	if got := st.PurgeExpired(); got != 2 {
		t.Fatalf("PurgeExpired() = %d, want 2", got)
	}
	if got := st.Len(); got != 1 {
		t.Fatalf("Len() after purge = %d, want 1", got)
	}
	if got := st.PurgeExpired(); got != 0 {
		t.Fatalf("second PurgeExpired() = %d, want 0", got)
	}

	// A non-positive TTL selects the default TTL.
	if got := NewSessionStore(0).ttl; got != DefaultSessionTTL {
		t.Fatalf("NewSessionStore(0).ttl = %v, want %v", got, DefaultSessionTTL)
	}
	if got := NewSessionStore(-time.Second).ttl; got != DefaultSessionTTL {
		t.Fatalf("NewSessionStore(-1s).ttl = %v, want %v", got, DefaultSessionTTL)
	}
}
