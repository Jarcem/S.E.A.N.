package auth

import (
	"testing"
	"time"

	"github.com/Jarcem/S.E.A.N/internal/domain"
)

func TestSessionExportImportHandoff(t *testing.T) {
	now := time.Date(2026, 12, 28, 0, 0, 0, 0, time.UTC)
	src := NewSessionStore(time.Hour)
	src.now = func() time.Time { return now }
	s1, err := src.Create(Principal{Kind: ActorTypeAPIKey, ID: "key_1", Role: "admin", ACLPolicyID: "acl_a", Scopes: ScopeSet{"search"}, Bindings: []domain.RoleBinding{{ID: "rb1", Subject: "key:key_1", Role: "reviewer", ACLPolicyID: "acl_b"}}})
	if err != nil {
		t.Fatal(err)
	}
	s2, err := src.Create(Principal{Kind: ActorTypeAPIKey, ID: "key_2", Role: "rd-agent", ACLPolicyID: "acl_a"})
	if err != nil {
		t.Fatal(err)
	}
	exported := src.ExportSessions()
	if len(exported) != 2 {
		t.Fatalf("exported sessions = %d, want 2", len(exported))
	}

	dst := NewSessionStore(time.Hour)
	dst.now = func() time.Time { return now.Add(10 * time.Minute) }
	if n := dst.ImportSessions(exported); n != 2 {
		t.Fatalf("imported sessions = %d, want 2", n)
	}
	got, ok := dst.Get(s1.Token)
	if !ok || got.Principal.ID != "key_1" || got.Principal.Role != "admin" || len(got.Principal.Bindings) != 1 || got.Principal.Bindings[0].Role != "reviewer" {
		t.Fatalf("imported session = %+v ok=%v", got, ok)
	}
	// Re-import is idempotent and never overwrites.
	exported[0].Principal.Role = "tampered"
	if n := dst.ImportSessions(exported); n != 0 {
		t.Fatalf("re-import added %d sessions, want 0", n)
	}
	got, _ = dst.Get(s2.Token)
	if got.Principal.Role != "rd-agent" {
		t.Fatalf("existing session overwritten: %+v", got)
	}
	// Expired sessions are not exported or imported.
	dst.now = func() time.Time { return now.Add(2 * time.Hour) }
	if got := dst.ExportSessions(); len(got) != 0 {
		t.Fatalf("expired sessions exported: %+v", got)
	}
	if n := dst.ImportSessions(exported); n != 0 {
		t.Fatalf("expired import added %d sessions, want 0", n)
	}
}
