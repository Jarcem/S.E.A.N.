package store

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/Jarcem/S.E.A.N/internal/config"
	"github.com/Jarcem/S.E.A.N/internal/domain"
)

func TestDeleteKnowledgeByID(t *testing.T) {
	ctx := context.Background()
	cfg := config.Config{DBBackend: "sqlite", SQLitePath: filepath.Join(t.TempDir(), "sean.db")}
	st, err := Open(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	now := domain.Now()
	k := domain.Knowledge{ID: "k_del", NodeID: "k_del", Title: "t", Summary: "s", ProjectID: "p", KnowledgeDomain: "d", ACLPolicyID: "acl", Status: "active", Confidence: 0.8, SourceType: "manual", Version: 1, CreatedAt: now, UpdatedAt: now}
	ch := domain.KnowledgeChunk{ID: "ch_del", KnowledgeID: "k_del", Content: "hello", ContentHash: "h", ACLPolicyID: "acl"}
	ev := domain.Evidence{ID: "ev_del", KnowledgeID: "k_del", EvidenceType: "manual", RefPath: "p", Quote: "q"}
	if err := st.SaveKnowledgeBundle(ctx, k, []domain.KnowledgeChunk{ch}, []domain.Evidence{ev}, "admin"); err != nil {
		t.Fatal(err)
	}
	if err := st.DeleteKnowledgeByID(ctx, "k_del"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.GetKnowledge(ctx, "k_del"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("knowledge still present after delete: %v", err)
	}
	if chunks, _ := st.GetKnowledgeChunks(ctx, "k_del"); len(chunks) != 0 {
		t.Fatalf("chunks remain: %d", len(chunks))
	}
}

func TestDeleteAuditBeforeAndClearContent(t *testing.T) {
	ctx := context.Background()
	cfg := config.Config{DBBackend: "sqlite", SQLitePath: filepath.Join(t.TempDir(), "sean.db")}
	st, err := Open(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	old := time.Now().UTC().Add(-200 * 24 * time.Hour).Format(time.RFC3339)
	_ = st.InsertAudit(ctx, domain.AuditEvent{ID: "audit_old", TS: old, Action: "test", Decision: "allow"})
	_ = st.InsertAudit(ctx, domain.AuditEvent{ID: "audit_new", TS: domain.Now(), Action: "test", Decision: "allow"})
	n, err := st.DeleteAuditBefore(ctx, time.Now().UTC().Add(-90*24*time.Hour).Format(time.RFC3339))
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("deleted = %d, want 1", n)
	}

	if _, _, err := st.InsertTurnConclusionIfAbsent(ctx, domain.TurnConclusion{ID: "turn_clear", SessionID: "s", TurnSeq: 1, ConclusionDigest: "digest", Content: "raw content", ContentHash: "h", Status: "distilled", CreatedAt: domain.Now()}); err != nil {
		t.Fatal(err)
	}
	if err := st.ClearTurnConclusionContent(ctx, "turn_clear"); err != nil {
		t.Fatal(err)
	}
	tc, err := st.GetTurnConclusionBySessionSeq(ctx, "s", 1)
	if err != nil {
		t.Fatal(err)
	}
	if tc.Content != "" || tc.ContentRef != "" {
		t.Fatalf("content not cleared: %q %q", tc.Content, tc.ContentRef)
	}
}

func TestDeleteOperationalLogsBefore(t *testing.T) {
	ctx := context.Background()
	cfg := config.Config{DBBackend: "sqlite", SQLitePath: filepath.Join(t.TempDir(), "sean.db")}
	st, err := Open(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	now := time.Now().UTC()
	old := now.Add(-10 * 24 * time.Hour).Format(time.RFC3339Nano)
	recent := now.Add(-24 * time.Hour).Format(time.RFC3339Nano)
	cutoff := now.Add(-5 * 24 * time.Hour).Format(time.RFC3339Nano)

	insertEvent := func(id, createdAt string) {
		t.Helper()
		if err := st.InsertSearchEvent(ctx, domain.SearchEvent{ID: id, CreatedAt: createdAt}); err != nil {
			t.Fatal(err)
		}
	}
	insertFeedback := func(id, searchID, createdAt string) {
		t.Helper()
		rows := []domain.SearchFeedback{{
			ID: id, SearchID: searchID, KnowledgeID: "k1", Verdict: "adopted", TaskOutcome: "success",
			CreatedAt: createdAt, UpdatedAt: createdAt,
		}}
		if err := st.ReplaceSearchFeedback(ctx, searchID, rows); err != nil {
			t.Fatal(err)
		}
	}
	// Expired search + expired feedback: both go.
	insertEvent("srch_old", old)
	insertFeedback("sf_old", "srch_old", old)
	// Expired search with recent feedback: feedback must still go before the event.
	insertEvent("srch_old_recent_feedback", old)
	insertFeedback("sf_old_event_recent_feedback", "srch_old_recent_feedback", recent)
	// Recent search with expired feedback: feedback goes, search stays.
	insertEvent("srch_recent_old_feedback", recent)
	insertFeedback("sf_recent_event_old_feedback", "srch_recent_old_feedback", old)
	// Recent search + recent feedback: both stay.
	insertEvent("srch_recent", recent)
	insertFeedback("sf_recent", "srch_recent", recent)
	if err := st.InsertWikiHintEvent(ctx, domain.WikiHintEvent{ID: "hint_old", SessionID: "s", TurnID: "1", CreatedAt: old}); err != nil {
		t.Fatal(err)
	}
	if err := st.InsertWikiHintEvent(ctx, domain.WikiHintEvent{ID: "hint_recent", SessionID: "s", TurnID: "2", CreatedAt: recent}); err != nil {
		t.Fatal(err)
	}

	counts, err := st.DeleteOperationalLogsBefore(ctx, cutoff)
	if err != nil {
		t.Fatal(err)
	}
	if counts.SearchFeedback != 3 || counts.SearchEvents != 2 || counts.WikiHintEvents != 1 {
		t.Fatalf("counts = %+v, want search_feedback=3 search_event=2 wiki_hint_event=1", counts)
	}
	for _, id := range []string{"srch_old", "srch_old_recent_feedback"} {
		if _, err := st.GetSearchEvent(ctx, id); !errors.Is(err, ErrNotFound) {
			t.Fatalf("old search event %s still present: %v", id, err)
		}
	}
	for _, id := range []string{"srch_recent_old_feedback", "srch_recent"} {
		if _, err := st.GetSearchEvent(ctx, id); err != nil {
			t.Fatalf("recent search event %s missing: %v", id, err)
		}
	}
	checkCount := func(table string, want int) {
		t.Helper()
		var got int
		if err := st.DB.QueryRowContext(ctx, "SELECT COUNT(*) FROM "+table).Scan(&got); err != nil {
			t.Fatal(err)
		}
		if got != want {
			t.Fatalf("%s rows = %d, want %d", table, got, want)
		}
	}
	checkCount("search_event", 2)
	checkCount("search_feedback", 1)
	checkCount("wiki_hint_event", 1)
	var keptFeedback string
	if err := st.DB.QueryRowContext(ctx, "SELECT id FROM search_feedback").Scan(&keptFeedback); err != nil {
		t.Fatal(err)
	}
	if keptFeedback != "sf_recent" {
		t.Fatalf("kept feedback = %q, want sf_recent", keptFeedback)
	}
	var keptHint string
	if err := st.DB.QueryRowContext(ctx, "SELECT id FROM wiki_hint_event").Scan(&keptHint); err != nil {
		t.Fatal(err)
	}
	if keptHint != "hint_recent" {
		t.Fatalf("kept hint = %q, want hint_recent", keptHint)
	}
}

func TestListExpiringBetween(t *testing.T) {
	ctx := context.Background()
	cfg := config.Config{DBBackend: "sqlite", SQLitePath: filepath.Join(t.TempDir(), "sean.db")}
	st, err := Open(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	now := time.Now().UTC()
	after := now.Format(time.RFC3339Nano)
	until := now.Add(7 * 24 * time.Hour).Format(time.RFC3339Nano)
	past := now.Add(-time.Hour).Format(time.RFC3339Nano)
	soon := now.Add(3 * 24 * time.Hour).Format(time.RFC3339Nano)
	late := now.Add(10 * 24 * time.Hour).Format(time.RFC3339Nano)
	inAnHour := now.Add(time.Hour).Format(time.RFC3339Nano)
	ts := domain.Now()
	save := func(id, status string, validTo *string) {
		t.Helper()
		k := domain.Knowledge{ID: id, NodeID: id, Title: "t", Summary: "s", ProjectID: "p", KnowledgeDomain: "d", ACLPolicyID: "acl", Status: status, Confidence: 0.8, SourceType: "manual", Version: 1, ValidTo: validTo, CreatedAt: ts, UpdatedAt: ts}
		ch := domain.KnowledgeChunk{ID: id + "_c", KnowledgeID: id, Content: "content", ContentHash: "h", ACLPolicyID: "acl"}
		if err := st.SaveKnowledgeBundle(ctx, k, []domain.KnowledgeChunk{ch}, nil, "admin"); err != nil {
			t.Fatal(err)
		}
	}
	save("k_past", "active", &past)
	save("k_prov", "provisional", &soon)
	save("k_soon", "active", &soon)
	save("k_edge", "active", &until)
	save("k_late", "active", &late)
	save("k_rejected", "rejected", &inAnHour)
	save("k_no_valid", "active", nil)

	list, err := st.ListExpiringBetween(ctx, after, until)
	if err != nil {
		t.Fatal(err)
	}
	got := make([]string, 0, len(list))
	for _, k := range list {
		got = append(got, k.ID)
	}
	want := []string{"k_prov", "k_soon", "k_edge"}
	if len(got) != len(want) {
		t.Fatalf("expiring ids = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("expiring ids = %v, want %v", got, want)
		}
	}
}

func TestCreateExpiryReviewTicketIfAbsent(t *testing.T) {
	ctx := context.Background()
	cfg := config.Config{DBBackend: "sqlite", SQLitePath: filepath.Join(t.TempDir(), "sean.db")}
	st, err := Open(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	newTicket := func(id, knowledgeID string) domain.DecisionTicket {
		return domain.DecisionTicket{ID: id, KnowledgeID: knowledgeID, Kind: "expiry_review", Reason: "expiring soon", Status: "open", CreatedBy: "system", CreatedAt: domain.Now()}
	}
	created, err := st.CreateExpiryReviewTicketIfAbsent(ctx, newTicket("ticket_exp_1", "k_ticket_1"))
	if err != nil {
		t.Fatal(err)
	}
	if !created {
		t.Fatal("first expiry review ticket was not created")
	}
	created, err = st.CreateExpiryReviewTicketIfAbsent(ctx, newTicket("ticket_exp_2", "k_ticket_1"))
	if err != nil {
		t.Fatal(err)
	}
	if created {
		t.Fatal("duplicate open expiry review ticket was created")
	}

	// Any open ticket for the item already covers human review, so expiry
	// ticket generation must not add a second open ticket.
	if err := st.CreateDecisionTicket(ctx, domain.DecisionTicket{ID: "ticket_conflict_1", KnowledgeID: "k_ticket_2", Kind: "conflict", Reason: "need review", Status: "open", CreatedBy: "system", CreatedAt: domain.Now()}); err != nil {
		t.Fatal(err)
	}
	created, err = st.CreateExpiryReviewTicketIfAbsent(ctx, newTicket("ticket_exp_3", "k_ticket_2"))
	if err != nil {
		t.Fatal(err)
	}
	if created {
		t.Fatal("expiry review ticket created despite an existing open ticket for the knowledge")
	}

	// Once the existing ticket is decided, a later expiry run may open a
	// review ticket for the still-active knowledge item.
	if _, _, err := st.DecideDecisionTicket(ctx, "ticket_conflict_1", "rejected", "admin", "handled"); err != nil {
		t.Fatal(err)
	}
	created, err = st.CreateExpiryReviewTicketIfAbsent(ctx, newTicket("ticket_exp_4", "k_ticket_2"))
	if err != nil {
		t.Fatal(err)
	}
	if !created {
		t.Fatal("expiry review ticket not created after existing ticket was closed")
	}

	open, err := st.ListDecisionTickets(ctx, "open", 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(open) != 2 {
		t.Fatalf("open tickets = %d, want 2: %+v", len(open), open)
	}
}
