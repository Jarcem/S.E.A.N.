package service

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/Jarcem/S.E.A.N/internal/domain"
)

// R-08 breaker coverage beyond distillation: propose_knowledge and observation
// promotion are attributed when a session exists, share hold/outcome helpers
// with distillation, and leave no-session behaviour unchanged.

func TestSessionBreakerProposeDuplicateOpensAndHoldsLaterCandidate(t *testing.T) {
	ctx := context.Background()
	s, st, acl, fake, _ := setupBreakerDuplicateService(t)
	const session = "sess-prop-dup"

	// Three duplicate proposals open the session's breaker.
	for i := 0; i < 3; i++ {
		res, err := s.ProposeKnowledge(ctx, ProposeInput{
			Title: fmt.Sprintf("Duplicate proposal %d", i+1), Summary: breakerDupSummary,
			ProjectID: "proj", KnowledgeDomain: "delivery", SourceType: "manual",
			Confidence: 0.99, Evidence: testProposalEvidence(), SessionID: session,
		}, "key_prop_dup", acl)
		if err != nil {
			t.Fatalf("duplicate proposal %d: %v", i+1, err)
		}
		if res.Next != "duplicate" {
			t.Fatalf("duplicate proposal %d = %+v, want next=duplicate", i+1, res)
		}
		status, found := breakerStatusFor(t, s, session)
		if !found || status.BadEvents != i+1 || status.Open != (i+1 >= 3) {
			t.Fatalf("after duplicate proposal %d: status=%+v found=%v, want bad_events=%d open=%v", i+1, status, found, i+1, i+1 >= 3)
		}
	}
	if rows := sessionKnowledge(t, st, session); len(rows) != 0 {
		t.Fatalf("duplicate proposals must not create knowledge: %+v", rows)
	}
	openAudits := auditEventsFor(t, st, "auto_publish_breaker_open", session)
	if len(openAudits) != 1 || !strings.Contains(openAudits[0].Detail, "trigger=duplicate") {
		t.Fatalf("breaker open audits = %+v, want one with trigger=duplicate", openAudits)
	}

	// A clean proposal in the same session is now held provisional with a review
	// ticket and hold audit, and never indexed or published.
	heldRes, err := s.ProposeKnowledge(ctx, ProposeInput{
		Title: "Held clean proposal", Summary: breakerHeldSummaryA,
		ProjectID: "proj", KnowledgeDomain: "delivery", SourceType: "manual",
		Confidence: 0.99, Evidence: testProposalEvidence(), SessionID: session,
	}, "key_prop_dup", acl)
	if err != nil {
		t.Fatalf("held clean proposal: %v", err)
	}
	if heldRes.Status != "provisional" || heldRes.Next != "quality_gate" {
		t.Fatalf("held clean proposal result = %+v, want provisional/quality_gate", heldRes)
	}
	held, err := st.GetKnowledge(ctx, heldRes.KnowledgeID)
	if err != nil {
		t.Fatal(err)
	}
	if held.Status != "provisional" || held.SourceSessionID != session {
		t.Fatalf("held proposal knowledge = status %q source_session %q, want provisional/%s", held.Status, held.SourceSessionID, session)
	}
	if fake.has(held.ID) {
		t.Fatal("breaker-held proposal must not be indexed")
	}
	if s.Wiki != nil {
		if _, _, err := s.Wiki.Read(held.ID); err == nil {
			t.Fatal("breaker-held proposal must not be published to wiki")
		}
	}
	if n := countTicketsFor(t, st, "open", held.ID, "quality_gate"); n != 1 {
		t.Fatalf("held proposal open quality_gate tickets = %d, want 1", n)
	}
	holdAudits := auditEventsFor(t, st, "auto_publish_breaker_hold", held.ID)
	if len(holdAudits) != 1 {
		t.Fatalf("held proposal auto_publish_breaker_hold audits = %d, want 1", len(holdAudits))
	}
	if !strings.Contains(holdAudits[0].Detail, "session="+session) || !strings.Contains(holdAudits[0].Detail, "bad_events=3") {
		t.Fatalf("held proposal audit detail = %q", holdAudits[0].Detail)
	}

	// Session isolation: another session's clean proposal still auto-publishes.
	otherSession := "sess-prop-other"
	otherRes, err := s.ProposeKnowledge(ctx, ProposeInput{
		Title: "Other session clean proposal", Summary: breakerCleanSummaryB,
		ProjectID: "proj", KnowledgeDomain: "delivery", SourceType: "manual",
		Confidence: 0.99, Evidence: testProposalEvidence(), SessionID: otherSession,
	}, "key_prop_other", acl)
	if err != nil {
		t.Fatalf("other session proposal: %v", err)
	}
	if otherRes.Status != "active" {
		t.Fatalf("other session proposal status = %q, want active", otherRes.Status)
	}
	other, err := st.GetKnowledge(ctx, otherRes.KnowledgeID)
	if err != nil {
		t.Fatal(err)
	}
	if !fake.has(other.ID) {
		t.Fatal("other session clean proposal should be indexed")
	}
	if s.Wiki != nil {
		if _, _, err := s.Wiki.Read(other.ID); err != nil {
			t.Fatalf("other session clean proposal missing from wiki: %v", err)
		}
	}
	if got := len(auditEventsFor(t, st, "auto_publish_breaker_hold", other.ID)); got != 0 {
		t.Fatalf("other session proposal should not be held by session %s: hold audits=%d", session, got)
	}

	// No-session proposals keep the existing behaviour: auto-publish, no
	// attribution and no breaker hold even while another session is open.
	noSessionRes, err := s.ProposeKnowledge(ctx, ProposeInput{
		Title: "No session clean proposal", Summary: "No-session proposals keep existing auto-publish behaviour.",
		ProjectID: "proj", KnowledgeDomain: "delivery", SourceType: "manual",
		Confidence: 0.99, Evidence: testProposalEvidence(),
	}, "key_prop_nosession", acl)
	if err != nil {
		t.Fatalf("no-session proposal: %v", err)
	}
	if noSessionRes.Status != "active" {
		t.Fatalf("no-session proposal status = %q, want active", noSessionRes.Status)
	}
	noSession, err := st.GetKnowledge(ctx, noSessionRes.KnowledgeID)
	if err != nil {
		t.Fatal(err)
	}
	if noSession.SourceSessionID != "" {
		t.Fatalf("no-session proposal source_session = %q, want empty", noSession.SourceSessionID)
	}
	if !fake.has(noSession.ID) {
		t.Fatal("no-session proposal should be indexed")
	}
	if got := len(auditEventsFor(t, st, "auto_publish_breaker_hold", noSession.ID)); got != 0 {
		t.Fatalf("no-session proposal must not be held: hold audits=%d", got)
	}
}

func TestSessionBreakerProposeRecordsOpenConflictEvents(t *testing.T) {
	ctx := context.Background()
	s, st, acl := testService(t)
	fake := &governanceIndexRecorder{}
	s.Search = fake
	seedCoverageKnowledge(t, s, domain.Knowledge{ID: "k_prop_conflict_existing", Title: "Existing deployment rule", Summary: govExistingSummary, ProjectID: "proj", KnowledgeDomain: "delivery", ACLPolicyID: acl, Status: "active", Confidence: 0.9, SourceType: "manual"})
	govCfg := DefaultGovernanceConfig()
	govCfg.LLMConflictResolution = false
	govCfg.ConflictSimilarity = 0.4
	govCfg.DedupThreshold = 0.995
	if _, err := s.SaveGovernanceConfig(ctx, govCfg, "test"); err != nil {
		t.Fatal(err)
	}
	const session = "sess-prop-conflict"
	candidates := []string{
		"Weekly deployment checklist prevents rollbacks after a failed release. alpha",
		"Weekly deployment checklist prevents rollbacks after a failed release. beta",
		"Weekly deployment checklist prevents rollbacks after a failed release. gamma",
	}
	for i, summary := range candidates {
		res, err := s.ProposeKnowledge(ctx, ProposeInput{
			Title: fmt.Sprintf("Conflict proposal %d", i+1), Summary: summary,
			ProjectID: "proj", KnowledgeDomain: "delivery", SourceType: "manual",
			Confidence: 0.99, Evidence: testProposalEvidence(), SessionID: session,
		}, "key_prop_conflict", acl)
		if err != nil {
			t.Fatalf("conflict proposal %d: %v", i+1, err)
		}
		if res.Status != "provisional" || res.Next != "conflict" {
			t.Fatalf("conflict proposal %d = %+v, want provisional/conflict", i+1, res)
		}
		status, found := breakerStatusFor(t, s, session)
		if !found || status.BadEvents != i+1 || status.Open != (i+1 >= 3) {
			t.Fatalf("conflict proposal %d: status=%+v found=%v, want bad_events=%d open=%v", i+1, status, found, i+1, i+1 >= 3)
		}
	}
	if ids := fake.indexedKnowledgeIDs(); len(ids) != 0 {
		t.Fatalf("conflict-held proposals must never be indexed, got %v", ids)
	}
	openAudits := auditEventsFor(t, st, "auto_publish_breaker_open", session)
	if len(openAudits) != 1 || !strings.Contains(openAudits[0].Detail, "trigger=open_conflict") {
		t.Fatalf("breaker open audits = %+v, want one with trigger=open_conflict", openAudits)
	}
}

func TestSessionBreakerProposeRecordsConflictRejectionEvents(t *testing.T) {
	ctx := context.Background()
	keepOld := governanceConflictReply(true, "keep_old", 0.95, "existing rule is authoritative")
	s, st, acl, fake, _ := setupGovernanceDistillation(t, govExistingSummary, govCandidateSummary, true, keepOld)
	govCfg := DefaultGovernanceConfig()
	govCfg.LLMConflictResolution = true
	govCfg.ConflictSimilarity = 0.4
	govCfg.DedupThreshold = 0.995
	if _, err := s.SaveGovernanceConfig(ctx, govCfg, "test"); err != nil {
		t.Fatal(err)
	}
	const session = "sess-prop-reject"
	candidates := []string{
		"Weekly deployment checklist prevents rollbacks after a failed release. alpha",
		"Weekly deployment checklist prevents rollbacks after a failed release. beta",
		"Weekly deployment checklist prevents rollbacks after a failed release. gamma",
	}
	for i, summary := range candidates {
		res, err := s.ProposeKnowledge(ctx, ProposeInput{
			Title: fmt.Sprintf("Rejected proposal %d", i+1), Summary: summary,
			ProjectID: "proj", KnowledgeDomain: "delivery", SourceType: "manual",
			Confidence: 0.99, Evidence: testProposalEvidence(), SessionID: session,
		}, "key_prop_reject", acl)
		if err != nil {
			t.Fatalf("rejected proposal %d: %v", i+1, err)
		}
		if res.Status != "rejected" || res.Next != "conflict_rejected" {
			t.Fatalf("rejected proposal %d = %+v, want rejected/conflict_rejected", i+1, res)
		}
		status, found := breakerStatusFor(t, s, session)
		if !found || status.BadEvents != i+1 || status.Open != (i+1 >= 3) {
			t.Fatalf("rejected proposal %d: status=%+v found=%v, want bad_events=%d open=%v", i+1, status, found, i+1, i+1 >= 3)
		}
	}
	if ids := fake.indexedKnowledgeIDs(); len(ids) != 0 {
		t.Fatalf("conflict-rejected proposals must never be indexed, got %v", ids)
	}
	openAudits := auditEventsFor(t, st, "auto_publish_breaker_open", session)
	if len(openAudits) != 1 || !strings.Contains(openAudits[0].Detail, "trigger=conflict_rejected") {
		t.Fatalf("breaker open audits = %+v, want one with trigger=conflict_rejected", openAudits)
	}
}

func TestSessionBreakerPromotionHoldsOnlyAttributedSession(t *testing.T) {
	ctx := context.Background()
	s, st, acl := testService(t)
	fake := &governanceIndexRecorder{}
	s.Search = fake
	const session = "sess-promo"
	for i := 0; i < 3; i++ {
		s.recordSessionBreakerEvent(ctx, session, breakerEventOpenConflict, "test", "promotion breaker precondition")
	}
	if open, _, _ := s.sessionBreakerOpenAt(ctx, session, time.Now().UTC()); !open {
		t.Fatal("precondition: promotion breaker should be open")
	}
	due := time.Now().UTC().Add(-time.Hour).Format(time.RFC3339Nano)
	heldSummary := "Canary release cadence stays weekly for the search service."
	otherSummary := "Support handovers include a written owner and expiry date."
	noSessionSummary := "Incident retrospectives are scheduled within two business days."
	seedCoverageKnowledge(t, s, domain.Knowledge{ID: "k_promo_held", Title: "Held observation", Summary: heldSummary, ProjectID: "proj", KnowledgeDomain: "delivery", ACLPolicyID: acl, Status: "observed", Confidence: 0.9, SourceType: "hybrid", SourceSessionID: session, ObservationUntil: &due})
	seedCoverageKnowledge(t, s, domain.Knowledge{ID: "k_promo_other", Title: "Other session observation", Summary: otherSummary, ProjectID: "proj", KnowledgeDomain: "delivery", ACLPolicyID: acl, Status: "observed", Confidence: 0.9, SourceType: "hybrid", SourceSessionID: "sess-other", ObservationUntil: &due})
	seedCoverageKnowledge(t, s, domain.Knowledge{ID: "k_promo_nosession", Title: "No session observation", Summary: noSessionSummary, ProjectID: "proj", KnowledgeDomain: "delivery", ACLPolicyID: acl, Status: "observed", Confidence: 0.9, SourceType: "hybrid", ObservationUntil: &due})

	n, err := s.PromoteObservations(ctx)
	if err != nil {
		t.Fatalf("PromoteObservations: %v", err)
	}
	if n != 2 {
		t.Fatalf("PromoteObservations promoted %d, want 2 (other session + no session)", n)
	}
	held, err := st.GetKnowledge(ctx, "k_promo_held")
	if err != nil {
		t.Fatal(err)
	}
	if held.Status != "provisional" {
		t.Fatalf("held promotion status = %q, want provisional", held.Status)
	}
	if held.ObservationUntil != nil {
		t.Fatalf("held promotion observation deadline = %v, want cleared", *held.ObservationUntil)
	}
	if fake.has("k_promo_held") {
		t.Fatal("held promotion must not be indexed")
	}
	if s.Wiki != nil {
		if _, _, err := s.Wiki.Read("k_promo_held"); err == nil {
			t.Fatal("held promotion must not be published to wiki")
		}
	}
	if n := countTicketsFor(t, st, "open", "k_promo_held", "quality_gate"); n != 1 {
		t.Fatalf("held promotion open quality_gate tickets = %d, want 1", n)
	}
	holdAudits := auditEventsFor(t, st, "auto_publish_breaker_hold", "k_promo_held")
	if len(holdAudits) != 1 {
		t.Fatalf("held promotion auto_publish_breaker_hold audits = %d, want 1", len(holdAudits))
	}
	if !strings.Contains(holdAudits[0].Detail, "session="+session) || !strings.Contains(holdAudits[0].Detail, "bad_events=3") {
		t.Fatalf("held promotion audit detail = %q", holdAudits[0].Detail)
	}
	for _, id := range []string{"k_promo_other", "k_promo_nosession"} {
		k, err := st.GetKnowledge(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		if k.Status != "active" {
			t.Fatalf("%s status = %q, want active", id, k.Status)
		}
		if k.ObservationUntil != nil {
			t.Fatalf("%s observation deadline = %v, want cleared", id, *k.ObservationUntil)
		}
		if !fake.has(id) {
			t.Fatalf("%s should be indexed", id)
		}
		if s.Wiki != nil {
			if _, _, err := s.Wiki.Read(id); err != nil {
				t.Fatalf("%s missing from wiki: %v", id, err)
			}
		}
		if got := len(auditEventsFor(t, st, "auto_publish_breaker_hold", id)); got != 0 {
			t.Fatalf("%s should not be held: hold audits=%d", id, got)
		}
	}
}

func TestSessionBreakerPromotionRecordsConflictEventsWithoutDoubleCounting(t *testing.T) {
	ctx := context.Background()
	s, st, acl := testService(t)
	fake := &governanceIndexRecorder{}
	s.Search = fake
	seedCoverageKnowledge(t, s, domain.Knowledge{ID: "k_promo_conflict_existing", Title: "Existing deployment rule", Summary: govExistingSummary, ProjectID: "proj", KnowledgeDomain: "delivery", ACLPolicyID: acl, Status: "active", Confidence: 0.9, SourceType: "manual"})
	due := time.Now().UTC().Add(-time.Hour).Format(time.RFC3339Nano)
	const session = "sess-promo-conflict"
	seedCoverageKnowledge(t, s, domain.Knowledge{ID: "k_promo_conflict", Title: "Observed deployment rule", Summary: govCandidateSummary, ProjectID: "proj", KnowledgeDomain: "delivery", ACLPolicyID: acl, Status: "observed", Confidence: 0.9, SourceType: "hybrid", SourceSessionID: session, ObservationUntil: &due})
	governanceConfigureConflict(t, s, govExistingSummary, govCandidateSummary, false)

	n, err := s.PromoteObservations(ctx)
	if err != nil || n != 0 {
		t.Fatalf("PromoteObservations = %d, %v; want 0, nil", n, err)
	}
	status, found := breakerStatusFor(t, s, session)
	if !found || status.BadEvents != 1 || status.Open {
		t.Fatalf("promotion conflict breaker status = %+v found=%v, want 1 closed event", status, found)
	}
	// Re-running promotion must not record the same conflict event again: the
	// candidate is now provisional and out of the observation queue.
	if n, err := s.PromoteObservations(ctx); err != nil || n != 0 {
		t.Fatalf("second PromoteObservations = %d, %v; want 0, nil", n, err)
	}
	if status, _ := breakerStatusFor(t, s, session); status.BadEvents != 1 {
		t.Fatalf("promotion replay recorded duplicate breaker events: %+v", status)
	}
	if n := countTicketsFor(t, st, "open", "k_promo_conflict", "conflict"); n != 1 {
		t.Fatalf("open promotion conflict tickets = %d, want 1", n)
	}
}

func TestSessionBreakerPromotionRecordsDuplicateEvents(t *testing.T) {
	ctx := context.Background()
	s, st, acl := testService(t)
	fake := &governanceIndexRecorder{}
	s.Search = fake
	const dupSummary = "Promotion duplicate anchor summary for the breaker."
	seedCoverageKnowledge(t, s, domain.Knowledge{ID: "k_promo_dup_existing", Title: "Existing duplicate anchor", Summary: dupSummary, ProjectID: "proj", KnowledgeDomain: "delivery", ACLPolicyID: acl, Status: "active", Confidence: 0.9, SourceType: "manual"})
	due := time.Now().UTC().Add(-time.Hour).Format(time.RFC3339Nano)
	const session = "sess-promo-dup"
	for i := 1; i <= 3; i++ {
		seedCoverageKnowledge(t, s, domain.Knowledge{ID: fmt.Sprintf("k_promo_dup_%d", i), Title: fmt.Sprintf("Observed duplicate %d", i), Summary: dupSummary, ProjectID: "proj", KnowledgeDomain: "delivery", ACLPolicyID: acl, Status: "observed", Confidence: 0.9, SourceType: "hybrid", SourceSessionID: session, ObservationUntil: &due})
	}
	n, err := s.PromoteObservations(ctx)
	if err != nil || n != 0 {
		t.Fatalf("PromoteObservations = %d, %v; want 0, nil", n, err)
	}
	for i := 1; i <= 3; i++ {
		id := fmt.Sprintf("k_promo_dup_%d", i)
		k, err := st.GetKnowledge(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		if k.Status != "provisional" {
			t.Fatalf("%s status = %q, want provisional duplicate hold", id, k.Status)
		}
		if fake.has(id) {
			t.Fatalf("%s duplicate promotion must not be indexed", id)
		}
		if !auditHas(t, st, "knowledge_duplicate", id) {
			t.Fatalf("%s missing knowledge_duplicate audit", id)
		}
		if got := countTicketsFor(t, st, "open", id, "quality_gate"); got != 1 {
			t.Fatalf("%s open quality_gate tickets = %d, want 1", id, got)
		}
	}
	status, found := breakerStatusFor(t, s, session)
	if !found || !status.Open || status.BadEvents != 3 {
		t.Fatalf("promotion duplicate breaker status = %+v found=%v, want open with 3 events", status, found)
	}
	openAudits := auditEventsFor(t, st, "auto_publish_breaker_open", session)
	if len(openAudits) != 1 || !strings.Contains(openAudits[0].Detail, "trigger=duplicate") {
		t.Fatalf("breaker open audits = %+v, want one with trigger=duplicate", openAudits)
	}
}
