package service

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/Jarcem/S.E.A.N/internal/domain"
	"github.com/Jarcem/S.E.A.N/internal/store"
)

func insertACLKey(t *testing.T, st *store.Store, id, acl string) {
	t.Helper()
	k := domain.APIKey{ID: id, KeyHash: "hash-" + id, Name: "agent-" + id, Role: "rd-agent", ACLPolicyID: acl, Status: "active", Scopes: []string{"*"}, CreatedAt: domain.Now()}
	if err := st.InsertAPIKey(context.Background(), k); err != nil {
		t.Fatalf("insert api key %s: %v", id, err)
	}
}

func createSecondACL(t *testing.T, st *store.Store, name string) string {
	t.Helper()
	acl, err := st.CreateACL(context.Background(), name, "cross-ACL isolation test")
	if err != nil {
		t.Fatalf("create ACL %s: %v", name, err)
	}
	return acl.ID
}

// rawInsertLegacyTurn bypasses InsertTurnConclusionIfAbsent to simulate legacy
// rows that were written before session ownership was enforced (including
// already-merged cross-ACL sessions).
func rawInsertLegacyTurn(t *testing.T, st *store.Store, id, sessionID string, turnSeq int, aclID, digest, content string) {
	t.Helper()
	now := domain.Now()
	_, err := st.DB.ExecContext(context.Background(), `INSERT INTO turn_conclusion(id,session_id,turn_seq,conclusion_digest,content,content_ref,content_hash,project_id,knowledge_domain,post_id,tool_call_summary,artifact_refs,status,created_at,acl_policy_id) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		id, sessionID, turnSeq, digest, content, "", "hash-"+id, "proj", "delivery", "", "", "[]", "submitted", now, aclID)
	if err != nil {
		t.Fatalf("raw insert legacy turn %s: %v", id, err)
	}
}

// TestCrossACLSessionReuseRejectedEverywhere covers the service boundary:
// the first ACL owns the session_id; a second ACL reusing it gets a clear
// conflict that wraps store.ErrConflict (HTTP 409) and never creates a turn,
// task or knowledge item; multiple keys in the owning ACL keep working.
func TestCrossACLSessionReuseRejectedEverywhere(t *testing.T) {
	ctx := context.Background()
	s, st, aclA := testService(t)
	// This flow jumps from turn 1 to turn 3 to prove same-ACL append works; pin
	// explicit skip so the default gap-wait policy does not defer turn 3.
	saveSkipGapConfig(t, s)
	aclB := createSecondACL(t, st, "session-acl-b")
	insertACLKey(t, st, "key_a", aclA)
	insertACLKey(t, st, "key_a2", aclA)
	insertACLKey(t, st, "key_b", aclB)

	const session = "cross-acl-shared-session"
	alpha := TurnEventInput{SessionID: session, TurnSeq: 1, ConclusionDigest: "Alpha deployment checklist", Content: "Alpha deployment checklist runbook for the payments team.", ProjectID: "proj", KnowledgeDomain: "delivery"}
	r, err := s.SubmitTurnConclusion(ctx, alpha, "key_a", aclA)
	if err != nil || r.EventID == "" || r.Duplicate {
		t.Fatalf("first ACL submit: %+v err=%v", r, err)
	}
	waitFor(t, "ACL A turn 1 distilled", func() bool {
		task, err := st.FindDistillationTask(ctx, session, 1)
		return err == nil && task.Status == "done"
	})
	all, err := st.ListAllKnowledge(ctx)
	if err != nil || len(all) != 1 || all[0].ACLPolicyID != aclA {
		t.Fatalf("after ACL A submit knowledge = %+v err=%v, want one ACL A row", all, err)
	}
	if all[0].SourceSessionID != session {
		t.Fatalf("knowledge source_session_id = %q, want original client session %q", all[0].SourceSessionID, session)
	}
	ev, err := st.GetEvidenceForKnowledge(ctx, all[0].ID)
	if err != nil || len(ev) != 1 || ev[0].RefPath != "session:"+session+"#turn-1" {
		t.Fatalf("evidence = %+v err=%v, want original session ref", ev, err)
	}

	// ACL B tries to append the next turn to ACL A's session: conflict, no row/task.
	beta := TurnEventInput{SessionID: session, TurnSeq: 2, ConclusionDigest: "Beta secret rollout", Content: "Beta secret rollout details that must stay in ACL B.", ProjectID: "proj", KnowledgeDomain: "delivery"}
	_, err = s.SubmitTurnConclusion(ctx, beta, "key_b", aclB)
	if err == nil {
		t.Fatal("cross-ACL append must be rejected")
	}
	if !errors.Is(err, store.ErrConflict) || !errors.Is(err, store.ErrSessionACLConflict) {
		t.Fatalf("cross-ACL append error = %v, want ErrSessionACLConflict wrapping ErrConflict", err)
	}
	if msg := err.Error(); !strings.Contains(msg, "ACL") || strings.Contains(msg, "different content") {
		t.Fatalf("cross-ACL append message is not the clear ownership conflict: %q", msg)
	}

	// Same turn_seq under ACL B is also a conflict, even with identical content
	// (not an idempotent duplicate).
	replay := alpha
	_, err = s.SubmitTurnConclusion(ctx, replay, "key_b", aclB)
	if err == nil || !errors.Is(err, store.ErrSessionACLConflict) || !errors.Is(err, store.ErrConflict) {
		t.Fatalf("cross-ACL replay error = %v, want ErrSessionACLConflict/ErrConflict", err)
	}
	// Same turn_seq under ACL B with different content reports ownership, not
	// the misleading "different content" conflict.
	conflicting := alpha
	conflicting.ConclusionDigest = "Different digest"
	conflicting.Content = "Different content"
	_, err = s.SubmitTurnConclusion(ctx, conflicting, "key_b", aclB)
	if err == nil || !errors.Is(err, store.ErrSessionACLConflict) || strings.Contains(err.Error(), "different content") {
		t.Fatalf("cross-ACL conflicting content error = %v, want clear ACL ownership conflict", err)
	}

	// No B turn or task was recorded and nothing was merged under ACL B.
	turns, err := st.ListTurnConclusionsBySessionRange(ctx, session, 1, 10)
	if err != nil || len(turns) != 1 || turns[0].TurnSeq != 1 || turns[0].ACLPolicyID != aclA {
		t.Fatalf("turns after rejected ACL B submits = %+v err=%v, want only ACL A turn 1", turns, err)
	}
	tasks, err := st.ListDistillationTasks(ctx, nil, 100)
	if err != nil || len(tasks) != 1 || tasks[0].ACLPolicyID != aclA || tasks[0].APIKeyID != "key_a" {
		t.Fatalf("tasks after rejected ACL B submits = %+v err=%v, want only ACL A task", tasks, err)
	}
	if bKnowledge, _ := st.ListKnowledge(ctx, []string{aclB}, "", "", true); len(bKnowledge) != 0 {
		t.Fatalf("ACL B gained knowledge from rejected session reuse: %+v", bKnowledge)
	}

	// A second key in the same owning ACL may append further turns.
	gamma := TurnEventInput{SessionID: session, TurnSeq: 3, ConclusionDigest: "Alpha warning policy", Content: "Alpha warning policy for production rollbacks.", ProjectID: "proj", KnowledgeDomain: "delivery"}
	r2, err := s.SubmitTurnConclusion(ctx, gamma, "key_a2", aclA)
	if err != nil || r2.EventID == "" || r2.Duplicate {
		t.Fatalf("same-ACL second key submit: %+v err=%v", r2, err)
	}
	waitFor(t, "same-ACL second key turn distilled", func() bool {
		task, err := st.FindDistillationTask(ctx, session, 3)
		return err == nil && task.Status == "done"
	})
	all, err = st.ListAllKnowledge(ctx)
	if err != nil || len(all) != 2 {
		t.Fatalf("knowledge after same-ACL second key = %+v err=%v, want 2 rows", all, err)
	}
	for _, k := range all {
		if k.ACLPolicyID != aclA {
			t.Fatalf("knowledge %s has ACL %q, want owning ACL %q", k.ID, k.ACLPolicyID, aclA)
		}
		if k.SourceSessionID != session {
			t.Fatalf("knowledge %s source_session_id = %q, want original %q", k.ID, k.SourceSessionID, session)
		}
		if strings.Contains(k.Summary, "Beta secret") {
			t.Fatalf("knowledge %s leaked rejected ACL B content: %q", k.ID, k.Summary)
		}
	}
	turns, _ = st.ListTurnConclusionsBySessionRange(ctx, session, 1, 10)
	if len(turns) != 2 || turns[0].TurnSeq != 1 || turns[1].TurnSeq != 3 {
		t.Fatalf("turns after same-ACL append = %+v, want turns 1 and 3", turns)
	}
	tasks, _ = st.ListDistillationTasks(ctx, nil, 100)
	if len(tasks) != 2 || tasks[0].ACLPolicyID != aclA || tasks[1].ACLPolicyID != aclA {
		t.Fatalf("tasks after same-ACL append = %+v, want two ACL A tasks", tasks)
	}
}

// TestProcessDistillationTaskRejectsACLMismatch verifies processing refuses
// tasks/turns whose ACL does not match the executing API key, and that a
// rejection never mutates the other ACL's turn or creates knowledge.
func TestProcessDistillationTaskRejectsACLMismatch(t *testing.T) {
	ctx := context.Background()
	s, st, aclA := testService(t)
	aclB := createSecondACL(t, st, "process-acl-b")
	insertACLKey(t, st, "key_a", aclA)
	insertACLKey(t, st, "key_b", aclB)
	now := domain.Now()

	seed := func(session string, turnACL, taskACL, apiKeyID string) (domain.TurnConclusion, domain.DistillationTask) {
		t.Helper()
		tc := domain.TurnConclusion{ID: domain.NewID("turn"), SessionID: session, TurnSeq: 1, ConclusionDigest: "digest " + session, Content: "content " + session, ContentHash: "hash-" + session, ACLPolicyID: turnACL, Status: "submitted", CreatedAt: now}
		if _, _, err := st.InsertTurnConclusionIfAbsent(ctx, tc); err != nil {
			t.Fatalf("seed turn %s: %v", session, err)
		}
		task := domain.DistillationTask{ID: domain.NewID("distill"), SessionID: session, TurnSeq: 1, APIKeyID: apiKeyID, ACLPolicyID: taskACL, Status: "pending", CreatedAt: now, UpdatedAt: now}
		if err := st.InsertDistillationTask(ctx, task); err != nil {
			t.Fatalf("seed task %s: %v", session, err)
		}
		return tc, task
	}

	cases := []struct {
		name       string
		session    string
		turnACL    string
		taskACL    string
		apiKeyID   string
		wantMsgSub string
	}{
		{"task-acl-mismatch-key-acl", "mismatch-task-key", aclB, aclA, "key_b", "belongs to ACL"},
		{"turn-acl-mismatch-key-acl", "mismatch-turn-key", aclA, aclB, "key_b", "turn conclusion"},
		{"forged-task-acl-vs-key", "forged-task-acl", aclA, aclA, "key_b", "belongs to ACL"},
		{"legacy-task-without-acl", "legacy-task-acl", aclA, "", "key_a", "no recorded ACL owner"},
		{"legacy-turn-without-acl", "legacy-turn-acl", "", aclA, "key_a", "no recorded ACL owner"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			turn, task := seed(tc.session, tc.turnACL, tc.taskACL, tc.apiKeyID)
			err := s.ProcessDistillationTask(ctx, task.ID)
			if err == nil {
				t.Fatal("expected ACL conflict error")
			}
			if !errors.Is(err, store.ErrSessionACLConflict) || !errors.Is(err, store.ErrConflict) {
				t.Fatalf("error = %v, want ErrSessionACLConflict wrapping ErrConflict", err)
			}
			if !strings.Contains(err.Error(), "ACL") || !strings.Contains(err.Error(), tc.wantMsgSub) {
				t.Fatalf("error message = %q, want mention of ACL and %q", err.Error(), tc.wantMsgSub)
			}
			gotTask, gerr := st.GetDistillationTask(ctx, task.ID)
			if gerr != nil {
				t.Fatal(gerr)
			}
			if gotTask.Status != "failed" || gotTask.ErrorMessage == "" {
				t.Fatalf("rejected task = %+v, want failed with reason", gotTask)
			}
			// The target turn must not be mutated by a rejected task.
			gotTurn, gerr := st.GetTurnConclusionBySessionSeq(ctx, tc.session, 1)
			if gerr != nil {
				t.Fatal(gerr)
			}
			if gotTurn.Status != "submitted" || gotTurn.Content != turn.Content || gotTurn.ACLPolicyID != tc.turnACL {
				t.Fatalf("rejected task mutated turn: got=%+v want status submitted content %q ACL %q", gotTurn, turn.Content, tc.turnACL)
			}
			all, kerr := st.ListAllKnowledge(ctx)
			if kerr != nil || len(all) != 0 {
				t.Fatalf("rejected task created knowledge: %+v err=%v", all, kerr)
			}
			audit, _ := st.ListAudit(ctx, 200, 0)
			found := false
			for _, a := range audit {
				if a.Action == "distill_acl_conflict" && a.ResourceID == task.ID && a.Decision == "deny" {
					found = true
				}
			}
			if !found {
				t.Fatalf("expected distill_acl_conflict deny audit for task %s", task.ID)
			}
		})
	}
}

// TestProcessDistillationTaskMergesOnlySameACLWithinWindow simulates a legacy
// already-merged session (direct cross-ACL and empty-ACL rows) and verifies
// distillation with a large merge window only ever reads/merges turns owned by
// the executing ACL, leaving other ACL rows untouched.
func TestProcessDistillationTaskMergesOnlySameACLWithinWindow(t *testing.T) {
	ctx := context.Background()
	s, st, aclA := testService(t)
	aclB := createSecondACL(t, st, "merge-acl-b")
	insertACLKey(t, st, "key_a", aclA)
	insertACLKey(t, st, "key_b", aclB)
	s.MVP.MergeWindowSec = 3600

	const session = "legacy-mixed-session"
	now := domain.Now()
	alphaContent := "Alpha only: the payments runbook requires a canary deploy."
	betaContent := "Beta secret: the pricing formula uses a private multiplier."
	legacyContent := "Legacy unowned: no ACL recorded for this row."
	seedTurn := domain.TurnConclusion{ID: "turn_alpha", SessionID: session, TurnSeq: 1, ConclusionDigest: "Alpha canary runbook", Content: alphaContent, ContentHash: "hash-alpha", ProjectID: "proj", KnowledgeDomain: "delivery", ACLPolicyID: aclA, Status: "submitted", CreatedAt: now}
	if _, created, err := st.InsertTurnConclusionIfAbsent(ctx, seedTurn); err != nil || !created {
		t.Fatalf("seed alpha turn: created=%v err=%v", created, err)
	}
	// Simulate legacy rows that bypass the store's ownership guard.
	rawInsertLegacyTurn(t, st, "turn_beta", session, 2, aclB, "Beta pricing secret", betaContent)
	rawInsertLegacyTurn(t, st, "turn_legacy", session, 3, "", "Legacy unowned digest", legacyContent)

	taskA := domain.DistillationTask{ID: "task_alpha", SessionID: session, TurnSeq: 1, APIKeyID: "key_a", ACLPolicyID: aclA, Status: "pending", CreatedAt: now, UpdatedAt: now}
	if err := st.InsertDistillationTask(ctx, taskA); err != nil {
		t.Fatal(err)
	}
	if err := s.ProcessDistillationTask(ctx, taskA.ID); err != nil {
		t.Fatalf("process ACL A task: %v", err)
	}

	all, err := st.ListAllKnowledge(ctx)
	if err != nil || len(all) != 1 {
		t.Fatalf("knowledge after ACL A process = %+v err=%v, want 1 row", all, err)
	}
	kA := all[0]
	if kA.ACLPolicyID != aclA || kA.SourceSessionID != session {
		t.Fatalf("ACL A knowledge scope = acl=%q source_session=%q, want %q/%q", kA.ACLPolicyID, kA.SourceSessionID, aclA, session)
	}
	if !strings.Contains(kA.Summary, "Alpha only") {
		t.Fatalf("ACL A knowledge missing alpha content: %q", kA.Summary)
	}
	for _, forbidden := range []string{"Beta secret", "pricing", "Legacy unowned"} {
		if strings.Contains(kA.Summary, forbidden) || strings.Contains(kA.Title, forbidden) {
			t.Fatalf("ACL A knowledge merged foreign content %q: title=%q summary=%q", forbidden, kA.Title, kA.Summary)
		}
	}
	ev, err := st.GetEvidenceForKnowledge(ctx, kA.ID)
	if err != nil || len(ev) != 1 || ev[0].RefPath != "session:"+session+"#turn-1" {
		t.Fatalf("ACL A evidence = %+v err=%v, want only session:%s#turn-1", ev, err, session)
	}
	chunks, err := st.GetKnowledgeChunks(ctx, kA.ID)
	if err != nil || len(chunks) != 1 || chunks[0].ACLPolicyID != aclA || strings.Contains(chunks[0].Content, "Beta") {
		t.Fatalf("ACL A chunks = %+v err=%v", chunks, err)
	}

	// Only ACL A's turn was finalized; ACL B and legacy rows remain untouched.
	gotAlpha, _ := st.GetTurnConclusionBySessionSeq(ctx, session, 1)
	if gotAlpha.Status != "distilled" {
		t.Fatalf("alpha turn status = %q, want distilled", gotAlpha.Status)
	}
	gotBeta, err := st.GetTurnConclusionBySessionSeq(ctx, session, 2)
	if err != nil || gotBeta.Status != "submitted" || gotBeta.Content != betaContent || gotBeta.ACLPolicyID != aclB {
		t.Fatalf("beta turn was mutated by ACL A processing: %+v err=%v", gotBeta, err)
	}
	gotLegacy, err := st.GetTurnConclusionBySessionSeq(ctx, session, 3)
	if err != nil || gotLegacy.Status != "submitted" || gotLegacy.Content != legacyContent || gotLegacy.ACLPolicyID != "" {
		t.Fatalf("legacy turn was mutated by ACL A processing: %+v err=%v", gotLegacy, err)
	}
	if bKnowledge, _ := st.ListKnowledge(ctx, []string{aclB}, "", "", true); len(bKnowledge) != 0 {
		t.Fatalf("ACL B knowledge appeared during ACL A processing: %+v", bKnowledge)
	}

	// Reset the watermark so ACL B's task fetch sees ACL A's turn in its
	// candidate range too; the ACL filter must still exclude it.
	if err := st.SetSessionState(ctx, session, 0); err != nil {
		t.Fatal(err)
	}
	taskB := domain.DistillationTask{ID: "task_beta", SessionID: session, TurnSeq: 2, APIKeyID: "key_b", ACLPolicyID: aclB, Status: "pending", CreatedAt: now, UpdatedAt: now}
	if err := st.InsertDistillationTask(ctx, taskB); err != nil {
		t.Fatal(err)
	}
	if err := s.ProcessDistillationTask(ctx, taskB.ID); err != nil {
		t.Fatalf("process ACL B task: %v", err)
	}

	all, err = st.ListAllKnowledge(ctx)
	if err != nil || len(all) != 2 {
		t.Fatalf("knowledge after ACL B process = %+v err=%v, want 2 rows", all, err)
	}
	var kB *domain.Knowledge
	for i := range all {
		if all[i].ACLPolicyID == aclB {
			kB = &all[i]
		}
	}
	if kB == nil {
		t.Fatalf("no ACL B knowledge created: %+v", all)
	}
	if !strings.Contains(kB.Summary, "Beta secret") || strings.Contains(kB.Summary, "Alpha only") || strings.Contains(kB.Summary, "Legacy unowned") {
		t.Fatalf("ACL B knowledge merged foreign content: %q", kB.Summary)
	}
	if kB.SourceSessionID != session {
		t.Fatalf("ACL B knowledge source_session_id = %q, want %q", kB.SourceSessionID, session)
	}
	evB, err := st.GetEvidenceForKnowledge(ctx, kB.ID)
	if err != nil || len(evB) != 1 || evB[0].RefPath != "session:"+session+"#turn-2" {
		t.Fatalf("ACL B evidence = %+v err=%v, want only session:%s#turn-2", evB, err, session)
	}
	gotLegacy, err = st.GetTurnConclusionBySessionSeq(ctx, session, 3)
	if err != nil || gotLegacy.Status != "submitted" || gotLegacy.Content != legacyContent {
		t.Fatalf("legacy turn was mutated by ACL B processing: %+v err=%v", gotLegacy, err)
	}
}

// TestDistillRejectsLegacyTaskACLWithoutTouchingTurn covers a task whose ACL was
// never resolved: processing must fail closed, leave the turn owned by the API
// key untouched, and create no knowledge.
func TestDistillRejectsLegacyTaskACLWithoutTouchingTurn(t *testing.T) {
	ctx := context.Background()
	s, st, aclA := testService(t)
	insertACLKey(t, st, "key_a", aclA)
	now := domain.Now()
	tc := domain.TurnConclusion{ID: "turn_legacy_task", SessionID: "sess-legacy-task", TurnSeq: 1, ConclusionDigest: "d", Content: "c", ContentHash: "h", ACLPolicyID: aclA, Status: "submitted", CreatedAt: now}
	if _, _, err := st.InsertTurnConclusionIfAbsent(ctx, tc); err != nil {
		t.Fatal(err)
	}
	task := domain.DistillationTask{ID: "task_legacy_acl", SessionID: "sess-legacy-task", TurnSeq: 1, APIKeyID: "key_a", ACLPolicyID: "", Status: "pending", CreatedAt: now, UpdatedAt: now}
	if err := st.InsertDistillationTask(ctx, task); err != nil {
		t.Fatal(err)
	}
	err := s.ProcessDistillationTask(ctx, task.ID)
	if err == nil || !errors.Is(err, store.ErrSessionACLConflict) {
		t.Fatalf("legacy task process error = %v, want ErrSessionACLConflict", err)
	}
	gotTask, _ := st.GetDistillationTask(ctx, task.ID)
	if gotTask.Attempt != 1 || gotTask.Status != "failed" {
		t.Fatalf("rejected legacy task = %+v, want failed/attempt 1", gotTask)
	}
	gotTurn, _ := st.GetTurnConclusionBySessionSeq(ctx, tc.SessionID, 1)
	if gotTurn.Status != "submitted" {
		t.Fatalf("legacy ACL task mutated turn status to %q", gotTurn.Status)
	}
	if all, _ := st.ListAllKnowledge(ctx); len(all) != 0 {
		t.Fatalf("rejected legacy ACL task created knowledge: %+v", all)
	}
}
