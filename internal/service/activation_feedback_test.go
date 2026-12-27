package service

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"testing"
	"time"

	"github.com/Jarcem/S.E.A.N/internal/activation"
	"github.com/Jarcem/S.E.A.N/internal/domain"
	"github.com/Jarcem/S.E.A.N/internal/store"
)

func enableFeedbackLearning(t *testing.T, s *Service, mutate func(*ActivationFeedbackConfig)) ActivationFeedbackConfig {
	t.Helper()
	cfg := DefaultActivationFeedbackConfig()
	cfg.Enabled = true
	if mutate != nil {
		mutate(&cfg)
	}
	saved, err := s.SaveActivationFeedbackConfig(context.Background(), cfg, "test")
	if err != nil {
		t.Fatalf("save feedback config: %v", err)
	}
	return saved
}

// insertFeedbackSearch writes one search_event and a complete feedback set.
// verdicts maps knowledge_id -> adopted|rejected|unused.
func insertFeedbackSearch(t *testing.T, s *Service, searchID, sessionID, outcome string, created time.Time, verdicts map[string]string) {
	t.Helper()
	ctx := context.Background()
	refs := make([]domain.SearchResultRef, 0, len(verdicts))
	rows := make([]domain.SearchFeedback, 0, len(verdicts))
	ts := created.UTC().Format(time.RFC3339Nano)
	for kid, verdict := range verdicts {
		refs = append(refs, domain.SearchResultRef{KnowledgeID: kid})
		rows = append(rows, domain.SearchFeedback{SearchID: searchID, KnowledgeID: kid, Verdict: verdict, TaskOutcome: outcome, CreatedAt: ts, UpdatedAt: ts})
	}
	raw, err := json.Marshal(refs)
	if err != nil {
		t.Fatal(err)
	}
	ev := domain.SearchEvent{ID: searchID, SessionID: sessionID, APIKeyID: "key_test", ActivationEnabled: true, ResultCount: len(refs), Results: string(raw), CreatedAt: ts}
	if _, err := s.St.GetSearchEvent(ctx, searchID); errors.Is(err, store.ErrNotFound) {
		if err := s.St.InsertSearchEvent(ctx, ev); err != nil {
			t.Fatalf("insert search event %s: %v", searchID, err)
		}
	} else if err != nil {
		t.Fatalf("get search event %s: %v", searchID, err)
	}
	if err := s.St.ReplaceSearchFeedback(ctx, searchID, rows); err != nil {
		t.Fatalf("replace feedback %s: %v", searchID, err)
	}
}

func feedbackEdgeWeight(t *testing.T, s *Service, src, dst string) (float64, bool) {
	t.Helper()
	edges, err := s.St.ListActivationEdgesByType(context.Background(), "feedback_cooccur")
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range edges {
		if e.SrcID == src && e.DstID == dst {
			if e.Source != "feedback" {
				t.Fatalf("feedback edge %s->%s source = %q, want feedback", src, dst, e.Source)
			}
			return e.Weight, true
		}
	}
	return 0, false
}

func feedbackEdgeCount(t *testing.T, s *Service) int {
	t.Helper()
	edges, err := s.St.ListActivationEdgesByType(context.Background(), "feedback_cooccur")
	if err != nil {
		t.Fatal(err)
	}
	return len(edges)
}

func auditsWithAction(t *testing.T, s *Service, action string) []domain.AuditEvent {
	t.Helper()
	events, err := s.St.ListAudit(context.Background(), 500, 0)
	if err != nil {
		t.Fatal(err)
	}
	out := []domain.AuditEvent{}
	for _, e := range events {
		if e.Action == action {
			out = append(out, e)
		}
	}
	return out
}

func TestActivationFeedbackConfigDefaultsAndValidation(t *testing.T) {
	ctx := context.Background()
	s, _, _ := testService(t)
	cfg, err := s.LoadActivationFeedbackConfig(ctx)
	if err != nil {
		t.Fatal(err)
	}
	want := DefaultActivationFeedbackConfig()
	if cfg != want {
		t.Fatalf("default config = %+v, want %+v", cfg, want)
	}
	if cfg.Enabled {
		t.Fatal("feedback learning must be disabled by default")
	}
	if cfg.WindowDays != 30 || cfg.InitialWeight != 0.2 || cfg.Cap != 0.9 || cfg.DeltaPos != 0.1 ||
		cfg.NegCoeff != 0.5 || cfg.DeltaNeg != 0.05 || cfg.MinAdoptedPerSearch != 2 ||
		cfg.MaxAdoptedPerSearch != 10 || cfg.SessionDedupeDays != 30 {
		t.Fatalf("unexpected locked defaults: %+v", cfg)
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("default config should validate: %v", err)
	}

	bad := []struct {
		name   string
		mutate func(*ActivationFeedbackConfig)
	}{
		{"window zero", func(c *ActivationFeedbackConfig) { c.WindowDays = 0 }},
		{"window too large", func(c *ActivationFeedbackConfig) { c.WindowDays = 366 }},
		{"initial zero", func(c *ActivationFeedbackConfig) { c.InitialWeight = 0 }},
		{"initial above cap", func(c *ActivationFeedbackConfig) { c.InitialWeight = 0.95 }},
		{"initial NaN", func(c *ActivationFeedbackConfig) { c.InitialWeight = math.NaN() }},
		{"cap zero", func(c *ActivationFeedbackConfig) { c.Cap = 0 }},
		{"cap above one", func(c *ActivationFeedbackConfig) { c.Cap = 1.2 }},
		{"delta pos zero", func(c *ActivationFeedbackConfig) { c.DeltaPos = 0 }},
		{"delta pos too large", func(c *ActivationFeedbackConfig) { c.DeltaPos = 1.5 }},
		{"neg coeff negative", func(c *ActivationFeedbackConfig) { c.NegCoeff = -0.1 }},
		{"neg coeff above one", func(c *ActivationFeedbackConfig) { c.NegCoeff = 1.1 }},
		{"delta neg negative", func(c *ActivationFeedbackConfig) { c.DeltaNeg = -0.01 }},
		{"delta neg above one", func(c *ActivationFeedbackConfig) { c.DeltaNeg = 1.1 }},
		{"min adopted one", func(c *ActivationFeedbackConfig) { c.MinAdoptedPerSearch = 1 }},
		{"min adopted too large", func(c *ActivationFeedbackConfig) { c.MinAdoptedPerSearch = 101 }},
		{"max adopted one", func(c *ActivationFeedbackConfig) { c.MaxAdoptedPerSearch = 1 }},
		{"max below min", func(c *ActivationFeedbackConfig) { c.MinAdoptedPerSearch = 5; c.MaxAdoptedPerSearch = 3 }},
		{"session dedupe zero", func(c *ActivationFeedbackConfig) { c.SessionDedupeDays = 0 }},
		{"session dedupe too large", func(c *ActivationFeedbackConfig) { c.SessionDedupeDays = 366 }},
	}
	for _, tc := range bad {
		t.Run(tc.name, func(t *testing.T) {
			c := DefaultActivationFeedbackConfig()
			tc.mutate(&c)
			if err := c.Validate(); err == nil {
				t.Fatalf("expected validation error for %+v", c)
			}
		})
	}

	// Invalid saves are rejected and do not persist or audit.
	c := DefaultActivationFeedbackConfig()
	c.WindowDays = 0
	if _, err := s.SaveActivationFeedbackConfig(ctx, c, "admin"); err == nil {
		t.Fatal("expected save to reject invalid config")
	}
	if got, _ := s.LoadActivationFeedbackConfig(ctx); got.WindowDays != 30 {
		t.Fatalf("invalid save changed persisted config: %+v", got)
	}
	if n := len(auditsWithAction(t, s, "config_change")); n != 0 {
		t.Fatalf("invalid save wrote %d config_change audits", n)
	}

	// Valid save persists and audits config_change.
	c = DefaultActivationFeedbackConfig()
	c.Enabled = true
	c.WindowDays = 45
	c.DeltaPos = 0.2
	if _, err := s.SaveActivationFeedbackConfig(ctx, c, "admin:test"); err != nil {
		t.Fatalf("save valid config: %v", err)
	}
	got, err := s.LoadActivationFeedbackConfig(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !got.Enabled || got.WindowDays != 45 || got.DeltaPos != 0.2 {
		t.Fatalf("persisted config = %+v", got)
	}
	events := auditsWithAction(t, s, "config_change")
	if len(events) != 1 || events[0].Actor != "admin:test" {
		t.Fatalf("config_change audits = %+v", events)
	}
}

func TestFeedbackLearningFormulaAndOutcomeWeights(t *testing.T) {
	ctx := context.Background()
	s, _, _ := testService(t)
	enableFeedbackLearning(t, s, nil)
	now := time.Now().UTC()

	// success: C_pos=1 => 0.2 + 0.1*1 = 0.3
	insertFeedbackSearch(t, s, "srch_success_ab", "sess-1", TaskOutcomeSuccess, now.Add(-5*time.Minute), map[string]string{"k_a": "adopted", "k_b": "adopted"})
	// partial: C_pos=0.5 => 0.2 + 0.1*0.5 = 0.25
	insertFeedbackSearch(t, s, "srch_partial_cd", "sess-2", TaskOutcomePartial, now.Add(-4*time.Minute), map[string]string{"k_c": "adopted", "k_d": "adopted"})
	// success with 3 adopted => all 3 pairs 0.3
	insertFeedbackSearch(t, s, "srch_success_ijk", "sess-3", TaskOutcomeSuccess, now.Add(-3*time.Minute), map[string]string{"k_i": "adopted", "k_j": "adopted", "k_k": "adopted"})
	// failed / unknown: no positive learning
	insertFeedbackSearch(t, s, "srch_failed_ef", "sess-4", TaskOutcomeFailed, now.Add(-2*time.Minute), map[string]string{"k_e": "adopted", "k_f": "adopted"})
	insertFeedbackSearch(t, s, "srch_unknown_gh", "sess-5", TaskOutcomeUnknown, now.Add(-1*time.Minute), map[string]string{"k_g": "adopted", "k_h": "adopted"})

	summary, err := s.RunFeedbackLearning(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if summary["enabled"] != 1 || summary["learned"] != 5 || summary["created"] != 5 || summary["pairs"] != 5 {
		t.Fatalf("unexpected first run summary: %+v", summary)
	}
	if w, ok := feedbackEdgeWeight(t, s, "k_a", "k_b"); !ok || math.Abs(w-0.3) > 1e-9 {
		t.Fatalf("success pair weight = %v ok=%v, want 0.3", w, ok)
	}
	if w, ok := feedbackEdgeWeight(t, s, "k_b", "k_a"); !ok || math.Abs(w-0.3) > 1e-9 {
		t.Fatalf("symmetric success pair weight = %v ok=%v, want 0.3", w, ok)
	}
	if w, ok := feedbackEdgeWeight(t, s, "k_c", "k_d"); !ok || math.Abs(w-0.25) > 1e-9 {
		t.Fatalf("partial pair weight = %v ok=%v, want 0.25", w, ok)
	}
	for _, p := range [][2]string{{"k_i", "k_j"}, {"k_i", "k_k"}, {"k_j", "k_k"}} {
		if w, ok := feedbackEdgeWeight(t, s, p[0], p[1]); !ok || math.Abs(w-0.3) > 1e-9 {
			t.Fatalf("3-adopted pair %v weight = %v ok=%v, want 0.3", p, w, ok)
		}
	}
	if _, ok := feedbackEdgeWeight(t, s, "k_e", "k_f"); ok {
		t.Fatal("failed outcome must not create a feedback edge")
	}
	if _, ok := feedbackEdgeWeight(t, s, "k_g", "k_h"); ok {
		t.Fatal("unknown outcome must not create a feedback edge")
	}
	if got := feedbackEdgeCount(t, s); got != 10 { // 1 success + 1 partial + 3 triple = 5 pairs * 2
		t.Fatalf("feedback edge rows = %d, want 10", got)
	}
	if n := len(auditsWithAction(t, s, auditActivationFeedbackLearned)); n != 5 {
		t.Fatalf("learned audits = %d, want 5", n)
	}

	// Idempotent rerun: same state => no rewrites, no new audits.
	beforeAudits := len(auditsWithAction(t, s, auditActivationFeedbackLearned))
	summary2, err := s.RunFeedbackLearning(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if summary2["learned"] != 0 || summary2["unchanged"] != 5 || summary2["removed"] != 0 {
		t.Fatalf("unexpected idempotent rerun summary: %+v", summary2)
	}
	if got := feedbackEdgeCount(t, s); got != 10 {
		t.Fatalf("feedback edge rows after rerun = %d, want 10", got)
	}
	if after := len(auditsWithAction(t, s, auditActivationFeedbackLearned)); after != beforeAudits {
		t.Fatalf("idempotent rerun added learned audits: before=%d after=%d", beforeAudits, after)
	}
}

func TestFeedbackLearningSessionDedupeAndAdoptedBounds(t *testing.T) {
	ctx := context.Background()
	s, _, _ := testService(t)
	enableFeedbackLearning(t, s, nil)
	now := time.Now().UTC()

	// Same session + same pair within 30 days counts once.
	insertFeedbackSearch(t, s, "srch_s1_a", "sess-1", TaskOutcomeSuccess, now.Add(-10*time.Minute), map[string]string{"k_a": "adopted", "k_b": "adopted"})
	insertFeedbackSearch(t, s, "srch_s1_b", "sess-1", TaskOutcomeSuccess, now.Add(-9*time.Minute), map[string]string{"k_a": "adopted", "k_b": "adopted"})
	// Different session counts again: C_pos=2 => 0.4.
	insertFeedbackSearch(t, s, "srch_s2", "sess-2", TaskOutcomeSuccess, now.Add(-8*time.Minute), map[string]string{"k_a": "adopted", "k_b": "adopted"})
	if _, err := s.RunFeedbackLearning(ctx); err != nil {
		t.Fatal(err)
	}
	if w, ok := feedbackEdgeWeight(t, s, "k_a", "k_b"); !ok || math.Abs(w-0.4) > 1e-9 {
		t.Fatalf("session dedupe weight = %v ok=%v, want 0.4", w, ok)
	}

	// A failed outcome does not consume the session dedupe slot.
	insertFeedbackSearch(t, s, "srch_fail_xy", "sess-3", TaskOutcomeFailed, now.Add(-7*time.Minute), map[string]string{"k_x": "adopted", "k_y": "adopted"})
	insertFeedbackSearch(t, s, "srch_ok_xy", "sess-3", TaskOutcomeSuccess, now.Add(-6*time.Minute), map[string]string{"k_x": "adopted", "k_y": "adopted"})
	if _, err := s.RunFeedbackLearning(ctx); err != nil {
		t.Fatal(err)
	}
	if w, ok := feedbackEdgeWeight(t, s, "k_x", "k_y"); !ok || math.Abs(w-0.3) > 1e-9 {
		t.Fatalf("failed search must not consume session dedupe: weight=%v ok=%v", w, ok)
	}

	// Fewer than min_adopted_per_search adopted items produce no positive pair.
	insertFeedbackSearch(t, s, "srch_single", "sess-4", TaskOutcomeSuccess, now.Add(-5*time.Minute), map[string]string{"k_single": "adopted", "k_other": "rejected"})
	if _, err := s.RunFeedbackLearning(ctx); err != nil {
		t.Fatal(err)
	}
	if _, ok := feedbackEdgeWeight(t, s, "k_single", "k_other"); ok {
		t.Fatal("single adopted item must not create a positive edge")
	}

	// Feedback without a session never learns.
	insertFeedbackSearch(t, s, "srch_nosess", "", TaskOutcomeSuccess, now.Add(-4*time.Minute), map[string]string{"k_ns1": "adopted", "k_ns2": "adopted"})
	if _, err := s.RunFeedbackLearning(ctx); err != nil {
		t.Fatal(err)
	}
	if _, ok := feedbackEdgeWeight(t, s, "k_ns1", "k_ns2"); ok {
		t.Fatal("feedback without session_id must not create an edge")
	}

	// More than max_adopted_per_search (10) adopted items are ignored and audited.
	many := map[string]string{}
	for i := 0; i < 11; i++ {
		many["k_m"+string(rune('a'+i))] = "adopted"
	}
	insertFeedbackSearch(t, s, "srch_too_many", "sess-5", TaskOutcomeSuccess, now.Add(-3*time.Minute), many)
	summary, err := s.RunFeedbackLearning(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if summary["ignored"] != 1 {
		t.Fatalf("ignored summary = %d, want 1", summary["ignored"])
	}
	if n := len(auditsWithAction(t, s, auditActivationFeedbackIgnored)); n != 1 {
		t.Fatalf("ignored audits = %d, want 1", n)
	}
	for _, e := range mustFeedbackEdges(t, s) {
		if e.SrcID == "k_ma" || e.SrcID == "k_mb" {
			t.Fatalf("over-max search created edge %+v", e)
		}
	}

	// Exactly max (10) adopted items is accepted: all 45 pairs exist.
	ten := map[string]string{}
	for i := 0; i < 10; i++ {
		ten["k_t"+string(rune('a'+i))] = "adopted"
	}
	insertFeedbackSearch(t, s, "srch_ten", "sess-6", TaskOutcomeSuccess, now.Add(-2*time.Minute), ten)
	if _, err := s.RunFeedbackLearning(ctx); err != nil {
		t.Fatal(err)
	}
	if n := len(mustFeedbackEdges(t, s)); n != 94 {
		t.Fatalf("expected 94 feedback edge rows (2+2+90), got %d", n)
	}
}

func mustFeedbackEdges(t *testing.T, s *Service) []domain.ActivationEdge {
	t.Helper()
	edges, err := s.St.ListActivationEdgesByType(context.Background(), "feedback_cooccur")
	if err != nil {
		t.Fatal(err)
	}
	return edges
}

func TestFeedbackLearningNegativePenaltyAndExplicitLinkSafety(t *testing.T) {
	ctx := context.Background()
	s, st, _ := testService(t)
	enableFeedbackLearning(t, s, nil)
	now := time.Now().UTC()

	// Existing explicit link that feedback must never modify.
	explicit := domain.ActivationEdge{SrcID: "k_a", DstID: "k_b", EdgeType: "explicit_link", Weight: 0.8, Source: "similarity", UpdatedAt: domain.Now()}
	sym := domain.ActivationEdge{SrcID: "k_b", DstID: "k_a", EdgeType: "explicit_link", Weight: 0.8, Source: "similarity", UpdatedAt: domain.Now()}
	if err := st.UpsertActivationEdge(ctx, explicit); err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertActivationEdge(ctx, sym); err != nil {
		t.Fatal(err)
	}

	// Two positive sessions for pair (a,b): C_pos=2 => version 0.4.
	insertFeedbackSearch(t, s, "srch_pos1", "sess-1", TaskOutcomeSuccess, now.Add(-6*time.Minute), map[string]string{"k_a": "adopted", "k_b": "adopted"})
	insertFeedbackSearch(t, s, "srch_pos2", "sess-2", TaskOutcomeSuccess, now.Add(-5*time.Minute), map[string]string{"k_a": "adopted", "k_b": "adopted"})
	if _, err := s.RunFeedbackLearning(ctx); err != nil {
		t.Fatal(err)
	}
	if w, ok := feedbackEdgeWeight(t, s, "k_a", "k_b"); !ok || math.Abs(w-0.4) > 1e-9 {
		t.Fatalf("initial positive weight = %v ok=%v, want 0.4", w, ok)
	}

	// Negative: a adopted, b rejected in another search => C_neg=1,
	// C_eff=2-0.5=1.5 => 0.2+0.1*1.5 = 0.35.
	insertFeedbackSearch(t, s, "srch_neg1", "sess-3", TaskOutcomeSuccess, now.Add(-4*time.Minute), map[string]string{"k_a": "adopted", "k_b": "rejected"})
	summary, err := s.RunFeedbackLearning(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if summary["updated"] != 1 || summary["penalized"] != 1 {
		t.Fatalf("negative update summary = %+v", summary)
	}
	if w, ok := feedbackEdgeWeight(t, s, "k_a", "k_b"); !ok || math.Abs(w-0.35) > 1e-9 {
		t.Fatalf("penalised weight = %v ok=%v, want 0.35", w, ok)
	}
	if n := len(auditsWithAction(t, s, auditActivationFeedbackRejectedPenalty)); n != 1 {
		t.Fatalf("rejected penalty audits = %d, want 1", n)
	}
	// Explicit link unchanged (weight and source).
	edges, err := st.ListActivationEdges(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range edges {
		if e.EdgeType == "explicit_link" && ((e.SrcID == "k_a" && e.DstID == "k_b") || (e.SrcID == "k_b" && e.DstID == "k_a")) {
			if e.Weight != 0.8 || e.Source != "similarity" {
				t.Fatalf("feedback modified explicit link: %+v", e)
			}
		}
	}

	// Negative without any positive evidence creates no negative edge.
	insertFeedbackSearch(t, s, "srch_neg_only", "sess-4", TaskOutcomeSuccess, now.Add(-3*time.Minute), map[string]string{"k_neg_a": "adopted", "k_neg_b": "rejected"})
	if _, err := s.RunFeedbackLearning(ctx); err != nil {
		t.Fatal(err)
	}
	if _, ok := feedbackEdgeWeight(t, s, "k_neg_a", "k_neg_b"); ok {
		t.Fatal("negative-only pair must not create a feedback edge")
	}

	// C_eff floors at zero: C_pos=1, C_neg=3 => weight returns to initial 0.2
	// and the edge stays because C_pos>0.
	insertFeedbackSearch(t, s, "srch_floor_pos", "sess-5", TaskOutcomeSuccess, now.Add(-3*time.Minute), map[string]string{"k_f1": "adopted", "k_f2": "adopted"})
	for i := 0; i < 3; i++ {
		insertFeedbackSearch(t, s, "srch_floor_neg"+string(rune('a'+i)), "sess-6-"+string(rune('a'+i)), TaskOutcomeFailed, now.Add(time.Duration(-3+i)*time.Minute), map[string]string{"k_f1": "adopted", "k_f2": "rejected"})
	}
	if _, err := s.RunFeedbackLearning(ctx); err != nil {
		t.Fatal(err)
	}
	if w, ok := feedbackEdgeWeight(t, s, "k_f1", "k_f2"); !ok || math.Abs(w-0.2) > 1e-9 {
		t.Fatalf("floored weight = %v ok=%v, want 0.2", w, ok)
	}
}

func TestFeedbackLearningRemovalChangedFeedbackAndStaleEdges(t *testing.T) {
	ctx := context.Background()
	s, st, _ := testService(t)
	enableFeedbackLearning(t, s, nil)
	now := time.Now().UTC()

	// Stale feedback_cooccur edge with no matching feedback is deleted.
	stale := domain.ActivationEdge{SrcID: "k_stale_a", DstID: "k_stale_b", EdgeType: "feedback_cooccur", Weight: 0.5, Source: "feedback", UpdatedAt: domain.Now()}
	staleRev := domain.ActivationEdge{SrcID: "k_stale_b", DstID: "k_stale_a", EdgeType: "feedback_cooccur", Weight: 0.5, Source: "feedback", UpdatedAt: domain.Now()}
	if err := st.UpsertActivationEdge(ctx, stale); err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertActivationEdge(ctx, staleRev); err != nil {
		t.Fatal(err)
	}
	summary, err := s.RunFeedbackLearning(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if summary["removed"] != 1 {
		t.Fatalf("stale removal summary = %+v", summary)
	}
	if _, ok := feedbackEdgeWeight(t, s, "k_stale_a", "k_stale_b"); ok {
		t.Fatal("stale feedback edge was not deleted")
	}
	if n := len(auditsWithAction(t, s, auditActivationFeedbackEdgeRemoved)); n != 1 {
		t.Fatalf("stale removal audits = %d, want 1", n)
	}

	// Positive search creates the edge; replacing its feedback with one
	// adopted + one rejected removes the edge (C_pos becomes 0).
	insertFeedbackSearch(t, s, "srch_ab", "sess-1", TaskOutcomeSuccess, now.Add(-5*time.Minute), map[string]string{"k_a": "adopted", "k_b": "adopted"})
	if _, err := s.RunFeedbackLearning(ctx); err != nil {
		t.Fatal(err)
	}
	if _, ok := feedbackEdgeWeight(t, s, "k_a", "k_b"); !ok {
		t.Fatal("expected feedback edge after adopted search")
	}
	insertFeedbackSearch(t, s, "srch_ab", "sess-1", TaskOutcomeSuccess, now.Add(-5*time.Minute), map[string]string{"k_a": "adopted", "k_b": "rejected"})
	summary, err = s.RunFeedbackLearning(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if summary["removed"] != 1 {
		t.Fatalf("changed-feedback removal summary = %+v", summary)
	}
	if _, ok := feedbackEdgeWeight(t, s, "k_a", "k_b"); ok {
		t.Fatal("edge remained after feedback changed to no positive evidence")
	}
	if _, ok := feedbackEdgeWeight(t, s, "k_b", "k_a"); ok {
		t.Fatal("reverse edge remained after feedback changed")
	}

	// Weight lowering when a second session changes/removes its feedback.
	insertFeedbackSearch(t, s, "srch_cd1", "sess-2", TaskOutcomeSuccess, now.Add(-4*time.Minute), map[string]string{"k_c": "adopted", "k_d": "adopted"})
	insertFeedbackSearch(t, s, "srch_cd2", "sess-3", TaskOutcomeSuccess, now.Add(-3*time.Minute), map[string]string{"k_c": "adopted", "k_d": "adopted"})
	if _, err := s.RunFeedbackLearning(ctx); err != nil {
		t.Fatal(err)
	}
	if w, ok := feedbackEdgeWeight(t, s, "k_c", "k_d"); !ok || math.Abs(w-0.4) > 1e-9 {
		t.Fatalf("two-session weight = %v ok=%v, want 0.4", w, ok)
	}
	// Change session 3 to rejected => C_pos=1, C_neg=1 => 0.25.
	insertFeedbackSearch(t, s, "srch_cd2", "sess-3", TaskOutcomeSuccess, now.Add(-3*time.Minute), map[string]string{"k_c": "adopted", "k_d": "rejected"})
	if _, err := s.RunFeedbackLearning(ctx); err != nil {
		t.Fatal(err)
	}
	if w, ok := feedbackEdgeWeight(t, s, "k_c", "k_d"); !ok || math.Abs(w-0.25) > 1e-9 {
		t.Fatalf("lowered weight = %v ok=%v, want 0.25", w, ok)
	}
}

func TestFeedbackLearningWindowAndDisabledDefault(t *testing.T) {
	ctx := context.Background()
	s, _, _ := testService(t)
	now := time.Now().UTC()

	// Disabled by default: even with feedback present, direct recompute and
	// maintenance are no-ops for feedback edges.
	insertFeedbackSearch(t, s, "srch_recent", "sess-1", TaskOutcomeSuccess, now.Add(-10*time.Minute), map[string]string{"k_a": "adopted", "k_b": "adopted"})
	summary, err := s.RunFeedbackLearning(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if summary["enabled"] != 0 || feedbackEdgeCount(t, s) != 0 {
		t.Fatalf("disabled feedback learning must be a no-op: summary=%+v edges=%d", summary, feedbackEdgeCount(t, s))
	}
	maint, err := s.RunActivationMaintenance(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if maint["feedback_enabled"] != 0 || feedbackEdgeCount(t, s) != 0 {
		t.Fatalf("maintenance must not learn feedback while disabled: %+v", maint)
	}

	// Old feedback outside the 30-day window is ignored; widening the window
	// brings it back because recomputation reads the current state.
	old := now.Add(-40 * 24 * time.Hour)
	insertFeedbackSearch(t, s, "srch_old", "sess-old", TaskOutcomeSuccess, old, map[string]string{"k_old1": "adopted", "k_old2": "adopted"})
	enableFeedbackLearning(t, s, nil)
	if _, err := s.RunFeedbackLearning(ctx); err != nil {
		t.Fatal(err)
	}
	if _, ok := feedbackEdgeWeight(t, s, "k_old1", "k_old2"); ok {
		t.Fatal("feedback outside the 30-day window must not create an edge")
	}
	if _, ok := feedbackEdgeWeight(t, s, "k_a", "k_b"); !ok {
		t.Fatal("recent feedback should have been learned once enabled")
	}
	enableFeedbackLearning(t, s, func(c *ActivationFeedbackConfig) { c.WindowDays = 60 })
	if _, err := s.RunFeedbackLearning(ctx); err != nil {
		t.Fatal(err)
	}
	if _, ok := feedbackEdgeWeight(t, s, "k_old1", "k_old2"); !ok {
		t.Fatal("widening window_days should learn 40-day-old feedback")
	}

	// Maintenance integrates feedback learning when enabled and reports counts.
	insertFeedbackSearch(t, s, "srch_maint", "sess-maint", TaskOutcomeSuccess, now.Add(-2*time.Minute), map[string]string{"k_m1": "adopted", "k_m2": "adopted"})
	maint, err = s.RunActivationMaintenance(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if maint["feedback_enabled"] != 1 || maint["feedback_learned"] < 1 || maint["learned"] < 1 {
		t.Fatalf("maintenance did not merge feedback summary: %+v", maint)
	}
	if _, ok := feedbackEdgeWeight(t, s, "k_m1", "k_m2"); !ok {
		t.Fatal("maintenance did not learn feedback edge")
	}

	// Snapshot version advances when feedback edges change (graph cache/snapshot invalidated).
	v1 := s.activationWeightVersion(ctx)
	insertFeedbackSearch(t, s, "srch_ver", "sess-ver", TaskOutcomeSuccess, now.Add(-1*time.Minute), map[string]string{"k_v1": "adopted", "k_v2": "adopted"})
	if _, err := s.RunFeedbackLearning(ctx); err != nil {
		t.Fatal(err)
	}
	if v2 := s.activationWeightVersion(ctx); v2 <= v1 {
		t.Fatalf("snapshot version did not advance after feedback learning: before=%d after=%d", v1, v2)
	}
}

func TestActivationGraphMergeRuleD5(t *testing.T) {
	edges := []domain.ActivationEdge{
		{SrcID: "a", DstID: "b", EdgeType: "implicit_cooccur", Weight: 0.6, Source: "hebbian"},
		{SrcID: "a", DstID: "b", EdgeType: "feedback_cooccur", Weight: 0.8, Source: "feedback"},
		{SrcID: "b", DstID: "a", EdgeType: "implicit_cooccur", Weight: 0.6, Source: "hebbian"},
		{SrcID: "b", DstID: "a", EdgeType: "feedback_cooccur", Weight: 0.8, Source: "feedback"},
		{SrcID: "a", DstID: "b", EdgeType: "explicit_link", Weight: 0.8, Source: "similarity"},
	}
	g := buildActivationGraph(edges)
	// a->b: explicit_link stays independent; implicit+feedback merge to one edge at max weight.
	toB := []activation.Edge{}
	for _, e := range g["a"] {
		if e.To == "b" {
			toB = append(toB, e)
		}
	}
	if len(toB) != 2 {
		t.Fatalf("a->b edges = %+v, want 2 (explicit + merged implicit/feedback)", toB)
	}
	var implicitCount, explicitCount int
	for _, e := range toB {
		switch e.Type {
		case "implicit_cooccur", "feedback_cooccur":
			implicitCount++
			if math.Abs(e.Weight-0.8) > 1e-9 || e.Type != "feedback_cooccur" {
				t.Fatalf("merged edge = %+v, want feedback_cooccur weight 0.8 (max)", e)
			}
		case "explicit_link":
			explicitCount++
			if math.Abs(e.Weight-0.8) > 1e-9 {
				t.Fatalf("explicit edge = %+v, want weight 0.8 unchanged", e)
			}
		}
	}
	if implicitCount != 1 || explicitCount != 1 {
		t.Fatalf("edge breakdown implicit/feedback=%d explicit=%d, want 1/1", implicitCount, explicitCount)
	}

	// Equal weights deterministically prefer feedback_cooccur.
	gTie := buildActivationGraph([]domain.ActivationEdge{
		{SrcID: "x", DstID: "y", EdgeType: "implicit_cooccur", Weight: 0.5, Source: "hebbian"},
		{SrcID: "x", DstID: "y", EdgeType: "feedback_cooccur", Weight: 0.5, Source: "feedback"},
	})
	xy := gTie["x"]
	if len(xy) != 1 || xy[0].Type != "feedback_cooccur" || math.Abs(xy[0].Weight-0.5) > 1e-9 {
		t.Fatalf("tie merge = %+v, want single feedback_cooccur edge weight 0.5", xy)
	}

	// Implicit alone is preserved (not dropped by the merge).
	gImplicit := buildActivationGraph([]domain.ActivationEdge{
		{SrcID: "p", DstID: "q", EdgeType: "implicit_cooccur", Weight: 0.45, Source: "hebbian"},
	})
	if len(gImplicit["p"]) != 1 || gImplicit["p"][0].Type != "implicit_cooccur" || math.Abs(gImplicit["p"][0].Weight-0.45) > 1e-9 {
		t.Fatalf("implicit-only graph = %+v", gImplicit["p"])
	}

	// Propagation uses exactly the merged edge: one trace step from a to b
	// for the implicit/feedback pair (not two doubled contributions).
	params := activation.Params{Alpha: 0.6, MaxHops: 1, Threshold: 0.1, EdgeScale: 0.4}
	_, path, err := g.PropagateWithTrace([]activation.Seed{{ID: "a"}}, params, nil, true)
	if err != nil {
		t.Fatal(err)
	}
	implicitSteps := 0
	for _, step := range path {
		if step.From == "a" && step.To == "b" && step.EdgeType != "explicit_link" {
			implicitSteps++
			if math.Abs(step.Weight-0.8) > 1e-9 {
				t.Fatalf("propagation step weight = %v, want merged max 0.8", step.Weight)
			}
		}
	}
	if implicitSteps != 1 {
		t.Fatalf("propagation traced %d implicit/feedback steps a->b, want 1: %+v", implicitSteps, path)
	}
}
