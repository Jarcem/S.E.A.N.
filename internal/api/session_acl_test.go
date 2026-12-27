package api

import (
	"net/http"
	"strings"
	"testing"
)

// TestTurnConclusionSessionACLBinding verifies the HTTP contract for fail-closed
// session ownership: the first ACL that submits a session_id owns it, a second
// ACL reusing that session_id gets 409, and same-ACL replays stay idempotent.
func TestTurnConclusionSessionACLBinding(t *testing.T) {
	f := newACLIsolationFixture(t)
	payload := map[string]any{
		"session_id":        "shared-acl-session",
		"turn_seq":          1,
		"conclusion_digest": "ACL A owns this session",
		"content":           "ACL-A-only conclusion content that must not reach ACL B.",
		"project_id":        "proj-isolation",
		"knowledge_domain":  "general",
	}

	respA, bodyA := postJSON(t, http.DefaultClient, f.ts.URL+"/api/events/turn-concluded", f.keyA, payload)
	if respA.StatusCode != http.StatusAccepted {
		t.Fatalf("first ACL session submit = %d: %s", respA.StatusCode, bodyA)
	}

	// A different ACL trying to reuse the same session_id is rejected rather
	// than allowed to append turns or merge content under its own ACL.
	respB, bodyB := postJSON(t, http.DefaultClient, f.ts.URL+"/api/events/turn-concluded", f.keyB, payload)
	if respB.StatusCode != http.StatusConflict {
		t.Fatalf("cross-ACL session reuse = %d, want 409: %s", respB.StatusCode, bodyB)
	}
	if !strings.Contains(string(bodyB), "another ACL") {
		t.Fatalf("cross-ACL conflict message is not clear: %s", bodyB)
	}

	// The owning ACL may replay the same turn idempotently.
	respA2, bodyA2 := postJSON(t, http.DefaultClient, f.ts.URL+"/api/events/turn-concluded", f.keyA, payload)
	if respA2.StatusCode != http.StatusAccepted {
		t.Fatalf("same-ACL replay = %d: %s", respA2.StatusCode, bodyA2)
	}
	if !strings.Contains(string(bodyA2), `"duplicate":true`) {
		t.Fatalf("same-ACL replay should be marked duplicate: %s", bodyA2)
	}

	var turns, tasks int
	if err := f.st.DB.QueryRow("SELECT COUNT(*) FROM turn_conclusion WHERE session_id = ?", "shared-acl-session").Scan(&turns); err != nil {
		t.Fatal(err)
	}
	if err := f.st.DB.QueryRow("SELECT COUNT(*) FROM distillation_task WHERE session_id = ?", "shared-acl-session").Scan(&tasks); err != nil {
		t.Fatal(err)
	}
	if turns != 1 || tasks != 1 {
		t.Fatalf("session rows after rejected cross-ACL reuse: turns=%d tasks=%d, want 1/1", turns, tasks)
	}
}
