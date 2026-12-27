package service

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Jarcem/S.E.A.N/internal/config"
	"github.com/Jarcem/S.E.A.N/internal/domain"
	"github.com/Jarcem/S.E.A.N/internal/store"
)

// R-08 same-session auto-publish circuit breaker tests. These reuse the fake
// OpenAI-compatible LLM and search recorder from governance_coverage_test.go.

const (
	breakerDupSummary    = "Weekly deployment checklist prevents rollbacks after a failed release."
	breakerCleanSummaryA = "Incident retrospectives are scheduled within two business days."
	breakerHeldSummaryA  = "Canary release cadence stays weekly for the search service."
	breakerCleanSummaryB = "Support handovers include a written owner and expiry date."
)

func setBreakerDistillReply(g *governanceLLM, summary string) {
	g.mu.Lock()
	g.distillReply = governanceDistillReply(summary)
	g.mu.Unlock()
}

// setupBreakerDuplicateService seeds an active knowledge item identical to the
// duplicate candidate summary so distillation hits the semantic dedup path.
func setupBreakerDuplicateService(t *testing.T) (*Service, *store.Store, string, *governanceIndexRecorder, *governanceLLM) {
	t.Helper()
	s, st, acl, fake, g := setupGovernanceDistillation(t, "", "", false, "")
	seedCoverageKnowledge(t, s, domain.Knowledge{
		ID: "k_existing_dup", Title: "Existing deployment rule", Summary: breakerDupSummary,
		ProjectID: "proj", KnowledgeDomain: "delivery", ACLPolicyID: acl,
		Status: "active", Confidence: 0.9, SourceType: "manual",
	})
	return s, st, acl, fake, g
}

func sessionKnowledge(t *testing.T, st *store.Store, sessionID string) []domain.Knowledge {
	t.Helper()
	all, err := st.ListAllKnowledge(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	out := make([]domain.Knowledge, 0)
	for _, k := range all {
		if k.SourceSessionID == sessionID {
			out = append(out, k)
		}
	}
	return out
}

func breakerStatusFor(t *testing.T, s *Service, sessionID string) (SessionBreakerStatus, bool) {
	t.Helper()
	monitor := s.SessionBreakerMonitor(context.Background())
	for _, st := range monitor.Sessions {
		if st.SessionID == sessionID {
			return st, true
		}
	}
	return SessionBreakerStatus{}, false
}

func auditEventsFor(t *testing.T, st *store.Store, action, resourceID string) []domain.AuditEvent {
	t.Helper()
	events, err := st.ListAudit(context.Background(), 500, 0)
	if err != nil {
		t.Fatal(err)
	}
	out := make([]domain.AuditEvent, 0)
	for _, e := range events {
		if e.Action != action {
			continue
		}
		if resourceID != "" && e.ResourceID != resourceID {
			continue
		}
		out = append(out, e)
	}
	return out
}

func runBreakerTurns(t *testing.T, s *Service, st *store.Store, acl, keyID, sessionID string, g *governanceLLM, summaries ...string) {
	t.Helper()
	for i, summary := range summaries {
		setBreakerDistillReply(g, summary)
		task := insertDistillTaskForTest(t, st, sessionID, i+1, keyID, acl, "pending")
		if err := s.ProcessDistillationTask(context.Background(), task.ID); err != nil {
			t.Fatalf("ProcessDistillationTask(turn=%d): %v", i+1, err)
		}
	}
}

func TestSessionBreakerOpensAfterConflictThreshold(t *testing.T) {
	ctx := context.Background()
	s, st, acl, fake, g := setupGovernanceDistillation(t, govExistingSummary, govCandidateSummary, false, "")
	// Make every distinct candidate summary conflict with the seeded item while
	// keeping candidates below the dedup threshold so each turn records a
	// conflict event (not a duplicate).
	govCfg := DefaultGovernanceConfig()
	govCfg.LLMConflictResolution = false
	govCfg.ConflictSimilarity = 0.4
	govCfg.DedupThreshold = 0.995
	if _, err := s.SaveGovernanceConfig(ctx, govCfg, "test"); err != nil {
		t.Fatal(err)
	}

	// Exercise the optional best-effort alert webhook on breaker open.
	alertCh := make(chan AlertEvent, 4)
	hook := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var events []AlertEvent
		if err := json.NewDecoder(r.Body).Decode(&events); err == nil {
			for _, ev := range events {
				alertCh <- ev
			}
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer hook.Close()
	ops := DefaultOperationsConfig()
	ops.AlertWebhookURL = hook.URL
	if _, err := s.SaveOperationsConfig(ctx, ops, "test"); err != nil {
		t.Fatal(err)
	}

	insertTestAPIKey(t, st, "key_breaker_conflict", acl)
	const session = "sess-breaker-conflict"
	candidates := []string{
		"Weekly deployment checklist prevents rollbacks after a failed release. alpha",
		"Weekly deployment checklist prevents rollbacks after a failed release. beta",
		"Weekly deployment checklist prevents rollbacks after a failed release. gamma",
	}
	for i, summary := range candidates {
		setBreakerDistillReply(g, summary)
		task := insertDistillTaskForTest(t, st, session, i+1, "key_breaker_conflict", acl, "pending")
		if err := s.ProcessDistillationTask(ctx, task.ID); err != nil {
			t.Fatalf("turn %d: %v", i+1, err)
		}
		status, found := breakerStatusFor(t, s, session)
		if !found {
			t.Fatalf("turn %d: session breaker status missing", i+1)
		}
		if status.BadEvents != i+1 {
			t.Fatalf("turn %d: bad_events = %d, want %d", i+1, status.BadEvents, i+1)
		}
		if wantOpen := i+1 >= 3; status.Open != wantOpen {
			t.Fatalf("turn %d: breaker open = %v, want %v (%+v)", i+1, status.Open, wantOpen, status)
		}
		rows := sessionKnowledge(t, st, session)
		if len(rows) != i+1 {
			t.Fatalf("turn %d: session knowledge rows = %d, want %d", i+1, len(rows), i+1)
		}
		for _, row := range rows {
			if row.Status != "provisional" {
				t.Fatalf("turn %d: conflict-held candidate %s status = %q, want provisional", i+1, row.ID, row.Status)
			}
			if n := countTicketsFor(t, st, "open", row.ID, "conflict"); n != 1 {
				t.Fatalf("turn %d: candidate %s open conflict tickets = %d, want 1", i+1, row.ID, n)
			}
		}
	}
	if ids := fake.indexedKnowledgeIDs(); len(ids) != 0 {
		t.Fatalf("conflict-held candidates must never be indexed, got %v", ids)
	}

	open, until, badEvents := s.sessionBreakerOpenAt(ctx, session, time.Now().UTC())
	if !open || badEvents != 3 {
		t.Fatalf("breaker after 3 conflict events: open=%v badEvents=%d, want true/3", open, badEvents)
	}
	now := time.Now().UTC()
	if until.Before(now.Add(59*time.Minute)) || until.After(now.Add(61*time.Minute)) {
		t.Fatalf("open_until = %s, want about 60 minutes from now", until.Format(time.RFC3339Nano))
	}

	openAudits := auditEventsFor(t, st, "auto_publish_breaker_open", session)
	if len(openAudits) != 1 {
		t.Fatalf("auto_publish_breaker_open audits = %d, want 1: %+v", len(openAudits), openAudits)
	}
	if !strings.Contains(openAudits[0].Detail, "bad_events=3") || !strings.Contains(openAudits[0].Detail, "trigger=open_conflict") {
		t.Fatalf("breaker open audit detail = %q", openAudits[0].Detail)
	}
	alertAudits := auditEventsFor(t, st, "alert", "auto_publish_breaker_open")
	if len(alertAudits) != 1 || !strings.Contains(alertAudits[0].Detail, session) {
		t.Fatalf("alert audits = %+v, want one containing session %s", alertAudits, session)
	}
	select {
	case ev := <-alertCh:
		if ev.Rule != "auto_publish_breaker_open" || ev.Severity != "P2" || !strings.Contains(ev.Message, session) {
			t.Fatalf("alert webhook event = %+v", ev)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("expected alert webhook when the breaker opened")
	}

	// Opening is idempotent: more bad events while already open keep the same
	// cooldown deadline and do not emit another audit/alert.
	before, err := s.loadSessionBreakerState(ctx, session)
	if err != nil {
		t.Fatal(err)
	}
	extra := s.recordSessionBreakerEvent(ctx, session, breakerEventOpenConflict, "test", "extra bad event while open")
	if !extra.Open || extra.OpenUntil != before.OpenUntil || extra.BadEvents != 4 {
		t.Fatalf("event while open = %+v, want still open with unchanged open_until and 4 events", extra)
	}
	after, err := s.loadSessionBreakerState(ctx, session)
	if err != nil {
		t.Fatal(err)
	}
	if after.Opens != 1 || after.OpenUntil != before.OpenUntil || after.OpenedAt != before.OpenedAt {
		t.Fatalf("re-open changed persisted state: before=%+v after=%+v", before, after)
	}
	if got := len(auditEventsFor(t, st, "auto_publish_breaker_open", session)); got != 1 {
		t.Fatalf("breaker open audits after extra event = %d, want 1", got)
	}
	if got := len(auditEventsFor(t, st, "alert", "auto_publish_breaker_open")); got != 1 {
		t.Fatalf("alert audits after extra event = %d, want 1", got)
	}
	select {
	case ev := <-alertCh:
		t.Fatalf("unexpected duplicate alert webhook: %+v", ev)
	default:
	}
}

func TestSessionBreakerDuplicateEventsHoldCleanCandidateAndIsolateSessions(t *testing.T) {
	ctx := context.Background()
	s, st, acl, fake, g := setupBreakerDuplicateService(t)
	insertTestAPIKey(t, st, "key_breaker_dup", acl)
	insertTestAPIKey(t, st, "key_breaker_iso", acl)
	const sessionA = "sess-breaker-a"
	const sessionB = "sess-breaker-b"

	// Two duplicate hits: bad events 1 and 2, breaker still closed.
	runBreakerTurns(t, s, st, acl, "key_breaker_dup", sessionA, g, breakerDupSummary, breakerDupSummary)
	if rows := sessionKnowledge(t, st, sessionA); len(rows) != 0 {
		t.Fatalf("duplicate hits must not create knowledge for session A: %+v", rows)
	}
	status, found := breakerStatusFor(t, s, sessionA)
	if !found || status.Open || status.BadEvents != 2 {
		t.Fatalf("after 2 duplicate hits: status=%+v found=%v, want closed with 2 bad events", status, found)
	}

	// A clean candidate in the middle auto-publishes normally and must NOT reset
	// the rolling window (rolling window is preferred for bursty sessions).
	setBreakerDistillReply(g, breakerCleanSummaryA)
	cleanTask := insertDistillTaskForTest(t, st, sessionA, 3, "key_breaker_dup", acl, "pending")
	if err := s.ProcessDistillationTask(ctx, cleanTask.ID); err != nil {
		t.Fatalf("clean candidate: %v", err)
	}
	cleanRows := sessionKnowledge(t, st, sessionA)
	if len(cleanRows) != 1 || cleanRows[0].Status != "active" {
		t.Fatalf("clean candidate rows = %+v, want one active row", cleanRows)
	}
	if !fake.has(cleanRows[0].ID) {
		t.Fatal("clean candidate should be indexed")
	}
	if s.Wiki != nil {
		if _, _, err := s.Wiki.Read(cleanRows[0].ID); err != nil {
			t.Fatalf("clean candidate missing from wiki: %v", err)
		}
	}
	if status, _ := breakerStatusFor(t, s, sessionA); status.Open || status.BadEvents != 2 {
		t.Fatalf("clean candidate must not count or reset bad events: %+v", status)
	}

	// Third duplicate hit reaches the threshold and opens the session breaker.
	setBreakerDistillReply(g, breakerDupSummary)
	dupTask := insertDistillTaskForTest(t, st, sessionA, 4, "key_breaker_dup", acl, "pending")
	if err := s.ProcessDistillationTask(ctx, dupTask.ID); err != nil {
		t.Fatalf("third duplicate hit: %v", err)
	}
	status, found = breakerStatusFor(t, s, sessionA)
	if !found || !status.Open || status.BadEvents != 3 {
		t.Fatalf("after 3 duplicate hits: status=%+v found=%v, want open with 3 bad events", status, found)
	}

	// A clean candidate that would otherwise auto-publish is held provisional
	// with a review ticket and audit, and never indexed or written to the Wiki.
	setBreakerDistillReply(g, breakerHeldSummaryA)
	heldTask := insertDistillTaskForTest(t, st, sessionA, 5, "key_breaker_dup", acl, "pending")
	if err := s.ProcessDistillationTask(ctx, heldTask.ID); err != nil {
		t.Fatalf("held clean candidate: %v", err)
	}
	rowsA := sessionKnowledge(t, st, sessionA)
	if len(rowsA) != 2 {
		t.Fatalf("session A knowledge rows = %d, want 2 (active + held)", len(rowsA))
	}
	var held *domain.Knowledge
	for i := range rowsA {
		if rowsA[i].ID != cleanRows[0].ID {
			held = &rowsA[i]
		}
	}
	if held == nil || held.Status != "provisional" {
		t.Fatalf("held candidate = %+v, want provisional", held)
	}
	if fake.has(held.ID) {
		t.Fatal("breaker-held candidate must not be indexed")
	}
	if s.Wiki != nil {
		if _, _, err := s.Wiki.Read(held.ID); err == nil {
			t.Fatal("breaker-held candidate must not be published to wiki")
		}
	}
	tickets, err := st.ListDecisionTickets(ctx, "open", 100)
	if err != nil {
		t.Fatal(err)
	}
	var heldTicket *domain.DecisionTicket
	for i := range tickets {
		if tickets[i].KnowledgeID == held.ID {
			heldTicket = &tickets[i]
		}
	}
	if heldTicket == nil {
		t.Fatal("breaker-held candidate must have an open review ticket")
	}
	if heldTicket.Kind != "quality_gate" || !strings.Contains(heldTicket.Reason, "session auto-publish breaker is open") {
		t.Fatalf("held ticket = %+v, want quality_gate with breaker reason", heldTicket)
	}
	holdAudits := auditEventsFor(t, st, "auto_publish_breaker_hold", held.ID)
	if len(holdAudits) != 1 {
		t.Fatalf("auto_publish_breaker_hold audits = %d, want 1", len(holdAudits))
	}
	if !strings.Contains(holdAudits[0].Detail, "session="+sessionA) || !strings.Contains(holdAudits[0].Detail, "bad_events=3") {
		t.Fatalf("hold audit detail = %q", holdAudits[0].Detail)
	}
	if got := len(auditEventsFor(t, st, "auto_publish_breaker_open", sessionA)); got != 1 {
		t.Fatalf("breaker open audits for session A = %d, want 1", got)
	}
	if got := len(auditEventsFor(t, st, "distill_duplicate", "")); got != 3 {
		t.Fatalf("distill_duplicate audits = %d, want 3 (one per duplicate hit)", got)
	}

	// Session isolation: opening A's breaker must not affect session B, which
	// still auto-publishes, indexes and writes to the Wiki.
	setBreakerDistillReply(g, breakerCleanSummaryB)
	taskB := insertDistillTaskForTest(t, st, sessionB, 1, "key_breaker_iso", acl, "pending")
	if err := s.ProcessDistillationTask(ctx, taskB.ID); err != nil {
		t.Fatalf("session B clean candidate: %v", err)
	}
	rowsB := sessionKnowledge(t, st, sessionB)
	if len(rowsB) != 1 || rowsB[0].Status != "active" {
		t.Fatalf("session B rows = %+v, want one active row", rowsB)
	}
	if !fake.has(rowsB[0].ID) {
		t.Fatal("session B clean candidate should be indexed")
	}
	if s.Wiki != nil {
		if _, _, err := s.Wiki.Read(rowsB[0].ID); err != nil {
			t.Fatalf("session B clean candidate missing from wiki: %v", err)
		}
	}
	if got := len(auditEventsFor(t, st, "auto_publish_breaker_hold", rowsB[0].ID)); got != 0 {
		t.Fatalf("session B should not be held by session A's breaker: hold audits=%d", got)
	}
	if statusB, foundB := breakerStatusFor(t, s, sessionB); foundB {
		t.Fatalf("session B should have no bad events: %+v", statusB)
	}
	if statusA, _ := breakerStatusFor(t, s, sessionA); !statusA.Open {
		t.Fatalf("session A breaker should remain open: %+v", statusA)
	}
}

func TestSessionBreakerCooldownExpiryResumesAutoPublish(t *testing.T) {
	ctx := context.Background()
	s, st, acl, fake, g := setupBreakerDuplicateService(t)
	insertTestAPIKey(t, st, "key_breaker_cool", acl)
	const session = "sess-breaker-cooldown"

	// Three duplicate hits open the breaker.
	setBreakerDistillReply(g, breakerDupSummary)
	for i := 1; i <= 3; i++ {
		task := insertDistillTaskForTest(t, st, session, i, "key_breaker_cool", acl, "pending")
		if err := s.ProcessDistillationTask(ctx, task.ID); err != nil {
			t.Fatalf("duplicate turn %d: %v", i, err)
		}
	}
	if status, found := breakerStatusFor(t, s, session); !found || !status.Open {
		t.Fatalf("breaker should be open before cooldown expiry: %+v found=%v", status, found)
	}

	// Simulate the cooldown elapsing while the bad events remain inside the
	// rolling window: only the persisted deadline moves into the past.
	key := sessionBreakerSettingKey(session)
	raw, ok, err := st.GetSetting(ctx, key)
	if err != nil || !ok {
		t.Fatalf("load breaker state: ok=%v err=%v", ok, err)
	}
	var state sessionBreakerState
	if err := json.Unmarshal([]byte(raw), &state); err != nil {
		t.Fatal(err)
	}
	if len(state.Events) != 3 {
		t.Fatalf("persisted breaker events = %d, want 3", len(state.Events))
	}
	state.OpenUntil = time.Now().UTC().Add(-time.Minute).Format(time.RFC3339Nano)
	encoded, err := json.Marshal(state)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetSetting(ctx, key, string(encoded)); err != nil {
		t.Fatal(err)
	}
	if open, _, _ := s.sessionBreakerOpenAt(ctx, session, time.Now().UTC()); open {
		t.Fatal("expired cooldown should no longer hold candidates")
	}

	// A clean candidate now auto-publishes, indexes and writes to the Wiki.
	setBreakerDistillReply(g, breakerHeldSummaryA)
	task := insertDistillTaskForTest(t, st, session, 4, "key_breaker_cool", acl, "pending")
	if err := s.ProcessDistillationTask(ctx, task.ID); err != nil {
		t.Fatalf("candidate after cooldown expiry: %v", err)
	}
	rows := sessionKnowledge(t, st, session)
	if len(rows) != 1 || rows[0].Status != "active" {
		t.Fatalf("after cooldown expiry rows = %+v, want one active row", rows)
	}
	if !fake.has(rows[0].ID) {
		t.Fatal("candidate after cooldown expiry should be indexed")
	}
	if s.Wiki != nil {
		if _, _, err := s.Wiki.Read(rows[0].ID); err != nil {
			t.Fatalf("candidate after cooldown expiry missing from wiki: %v", err)
		}
	}
	if got := len(auditEventsFor(t, st, "auto_publish_breaker_hold", rows[0].ID)); got != 0 {
		t.Fatalf("candidate after cooldown expiry must not be held: hold audits=%d", got)
	}
	if got := len(auditEventsFor(t, st, "auto_publish_breaker_open", session)); got != 1 {
		t.Fatalf("cooldown expiry must not re-open the breaker: open audits=%d", got)
	}
	if status, found := breakerStatusFor(t, s, session); found && status.Open {
		t.Fatalf("breaker should be closed after cooldown expiry: %+v", status)
	}
}

// TestSessionBreakerCountsRejectedConflictOutcomes drives three LLM keep_old
// rejections in one session and verifies each rejected conflict outcome counts
// toward the rolling window and opens the breaker at the threshold.
func TestSessionBreakerCountsRejectedConflictOutcomes(t *testing.T) {
	ctx := context.Background()
	keepOld := governanceConflictReply(true, "keep_old", 0.95, "existing rule is authoritative")
	s, st, acl, fake, g := setupGovernanceDistillation(t, govExistingSummary, govCandidateSummary, true, keepOld)
	govCfg := DefaultGovernanceConfig()
	govCfg.LLMConflictResolution = true
	govCfg.ConflictSimilarity = 0.4
	govCfg.DedupThreshold = 0.995
	if _, err := s.SaveGovernanceConfig(ctx, govCfg, "test"); err != nil {
		t.Fatal(err)
	}
	insertTestAPIKey(t, st, "key_breaker_reject", acl)
	const session = "sess-breaker-reject"
	candidates := []string{
		"Weekly deployment checklist prevents rollbacks after a failed release. alpha",
		"Weekly deployment checklist prevents rollbacks after a failed release. beta",
		"Weekly deployment checklist prevents rollbacks after a failed release. gamma",
	}
	for i, summary := range candidates {
		setBreakerDistillReply(g, summary)
		task := insertDistillTaskForTest(t, st, session, i+1, "key_breaker_reject", acl, "pending")
		if err := s.ProcessDistillationTask(ctx, task.ID); err != nil {
			t.Fatalf("rejected turn %d: %v", i+1, err)
		}
		status, found := breakerStatusFor(t, s, session)
		if !found || status.BadEvents != i+1 || status.Open != (i+1 >= 3) {
			t.Fatalf("turn %d: breaker status=%+v found=%v, want bad_events=%d open=%v", i+1, status, found, i+1, i+1 >= 3)
		}
	}
	rows := sessionKnowledge(t, st, session)
	if len(rows) != 3 {
		t.Fatalf("rejected candidates = %d, want 3", len(rows))
	}
	for _, row := range rows {
		if row.Status != "rejected" {
			t.Fatalf("candidate %s status = %q, want rejected", row.ID, row.Status)
		}
	}
	if ids := fake.indexedKnowledgeIDs(); len(ids) != 0 {
		t.Fatalf("rejected candidates must never be indexed, got %v", ids)
	}
	openAudits := auditEventsFor(t, st, "auto_publish_breaker_open", session)
	if len(openAudits) != 1 || !strings.Contains(openAudits[0].Detail, "trigger=conflict_rejected") {
		t.Fatalf("breaker open audits = %+v, want one with trigger=conflict_rejected", openAudits)
	}
}

func TestSessionBreakerWindowPruningAndConflictKinds(t *testing.T) {
	ctx := context.Background()
	s, _, _ := testService(t)
	const session = "sess-breaker-window"
	t0 := time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC)

	st1 := s.recordSessionBreakerEventAt(ctx, session, breakerEventOpenConflict, "test", "", t0)
	if st1.Open || st1.BadEvents != 1 {
		t.Fatalf("event 1 = %+v, want closed with 1 bad event", st1)
	}
	st2 := s.recordSessionBreakerEventAt(ctx, session, breakerEventConflictRejected, "test", "", t0.Add(time.Minute))
	if st2.Open || st2.BadEvents != 2 {
		t.Fatalf("event 2 = %+v, want closed with 2 bad events", st2)
	}

	// Two hours later the earlier events are outside the 60-minute window and
	// must be pruned, so a detector error starts a fresh window of 1.
	st3 := s.recordSessionBreakerEventAt(ctx, session, breakerEventDetectorError, "test", "", t0.Add(2*time.Hour))
	if st3.Open || st3.BadEvents != 1 || len(st3.Events) != 1 {
		t.Fatalf("event after window gap = %+v, want closed with 1 pruned-window event", st3)
	}

	// Two more bad outcomes inside the window reach threshold 3 and open.
	st4 := s.recordSessionBreakerEventAt(ctx, session, breakerEventOpenConflict, "test", "", t0.Add(2*time.Hour+10*time.Minute))
	if st4.Open || st4.BadEvents != 2 {
		t.Fatalf("event 4 = %+v, want closed with 2 bad events", st4)
	}
	st5 := s.recordSessionBreakerEventAt(ctx, session, breakerEventDuplicate, "test", "", t0.Add(2*time.Hour+20*time.Minute))
	wantUntil := t0.Add(2*time.Hour + 20*time.Minute + 60*time.Minute).Format(time.RFC3339Nano)
	if !st5.Open || st5.BadEvents != 3 || st5.OpenUntil != wantUntil {
		t.Fatalf("event 5 = %+v, want open with 3 bad events and open_until=%s", st5, wantUntil)
	}
	state, err := s.loadSessionBreakerState(ctx, session)
	if err != nil {
		t.Fatal(err)
	}
	if len(state.Events) != 3 || state.Opens != 1 || state.OpenUntil != wantUntil {
		t.Fatalf("persisted state = %+v, want 3 window events, opens=1, open_until=%s", state, wantUntil)
	}

	// Well past both the window and cooldown, the stale events are pruned and a
	// single fresh bad event does not re-open the breaker.
	st6 := s.recordSessionBreakerEventAt(ctx, session, breakerEventOpenConflict, "test", "", t0.Add(4*time.Hour+30*time.Minute))
	if st6.Open || st6.BadEvents != 1 || len(st6.Events) != 1 {
		t.Fatalf("event after cooldown+window = %+v, want closed with 1 fresh event", st6)
	}
}

func TestSessionBreakerDisabledDoesNotTrackOrOpen(t *testing.T) {
	ctx := context.Background()
	s, _, _ := testService(t)
	s.MVP.AutoPublishBreakerEnabled = false
	const session = "sess-breaker-disabled"
	t0 := time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC)
	for i := 0; i < 5; i++ {
		st := s.recordSessionBreakerEventAt(ctx, session, breakerEventOpenConflict, "test", "", t0.Add(time.Duration(i)*time.Minute))
		if st.Enabled || st.Open || st.BadEvents != 0 {
			t.Fatalf("disabled breaker recorded event %d: %+v", i+1, st)
		}
	}
	if monitor := s.SessionBreakerMonitor(ctx); monitor.Enabled || monitor.OpenSessions != 0 || len(monitor.Sessions) != 0 {
		t.Fatalf("disabled breaker monitor = %+v, want disabled/empty", monitor)
	}
	if open, _, _ := s.sessionBreakerOpenAt(ctx, session, t0.Add(time.Hour)); open {
		t.Fatal("disabled breaker must never hold candidates")
	}
}

// TestSessionBreakerStatePersistsAcrossRestart verifies the breaker state is
// stored in the shared settings table (not only in memory): a fresh Service
// built over the same store sees the open breaker, its deadline and events.
func TestSessionBreakerStatePersistsAcrossRestart(t *testing.T) {
	ctx := context.Background()
	s, st, _ := testService(t)
	const session = "sess-breaker-restart"
	t0 := time.Now().UTC()
	for i := 0; i < 3; i++ {
		s.recordSessionBreakerEventAt(ctx, session, breakerEventDuplicate, "test", "", t0.Add(time.Duration(i)*time.Second))
	}
	if open, _, _ := s.sessionBreakerOpenAt(ctx, session, t0.Add(10*time.Second)); !open {
		t.Fatal("precondition: breaker should be open before restart")
	}

	dir := t.TempDir()
	restarted, err := New(ctx, st, config.Config{
		DataDir: dir, DBBackend: "sqlite", SQLitePath: filepath.Join(dir, "sean.db"),
		ConfigSeed: 424242, EmbeddingDim: 32, SearchBackend: "embedded",
	})
	if err != nil {
		t.Fatal(err)
	}
	checkAt := t0.Add(10 * time.Second)
	open, until, badEvents := restarted.sessionBreakerOpenAt(ctx, session, checkAt)
	if !open || badEvents != 3 {
		t.Fatalf("restarted breaker open=%v badEvents=%d, want true/3", open, badEvents)
	}
	if until.Before(t0.Add(59 * time.Minute)) {
		t.Fatalf("restarted open_until = %s, want about 60 minutes from t0", until.Format(time.RFC3339Nano))
	}
	monitor := restarted.SessionBreakerMonitor(ctx)
	if monitor.OpenSessions != 1 || len(monitor.Sessions) != 1 || monitor.Sessions[0].SessionID != session {
		t.Fatalf("restarted monitor = %+v", monitor)
	}
}
