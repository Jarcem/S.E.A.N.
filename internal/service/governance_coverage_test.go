package service

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Jarcem/S.E.A.N/internal/backend"
	"github.com/Jarcem/S.E.A.N/internal/domain"
	"github.com/Jarcem/S.E.A.N/internal/llm"
	"github.com/Jarcem/S.E.A.N/internal/search"
	"github.com/Jarcem/S.E.A.N/internal/store"
)

const (
	govExistingSummary  = "Deployment checklist prevents rollback incidents in production."
	govCandidateSummary = "Weekly deployment checklist prevents rollbacks after a failed release."
)

// governanceIndexRecorder is a fake SearchBackend that records index/delete
// calls and keeps a simulated set of currently indexed knowledge ids so tests
// can assert both the calls made and the resulting index state.
type governanceIndexRecorder struct {
	mu      sync.Mutex
	indexed []backend.IndexChunk
	deleted []string
	present map[string]bool
}

func (r *governanceIndexRecorder) Index(ctx context.Context, chunks []backend.IndexChunk) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.indexed = append(r.indexed, chunks...)
	if r.present == nil {
		r.present = map[string]bool{}
	}
	for _, c := range chunks {
		r.present[c.KnowledgeID] = true
	}
	return nil
}

func (r *governanceIndexRecorder) Search(ctx context.Context, query backend.SearchQuery) ([]backend.SearchHit, error) {
	return nil, nil
}

func (r *governanceIndexRecorder) DeleteKnowledge(ctx context.Context, knowledgeIDs []string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.deleted = append(r.deleted, knowledgeIDs...)
	for _, id := range knowledgeIDs {
		delete(r.present, id)
	}
	return nil
}

func (r *governanceIndexRecorder) Health(ctx context.Context) error { return nil }

func (r *governanceIndexRecorder) markIndexed(ids ...string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.present == nil {
		r.present = map[string]bool{}
	}
	for _, id := range ids {
		r.present[id] = true
	}
}

func (r *governanceIndexRecorder) indexedKnowledgeIDs() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	seen := map[string]bool{}
	out := []string{}
	for _, c := range r.indexed {
		if !seen[c.KnowledgeID] {
			seen[c.KnowledgeID] = true
			out = append(out, c.KnowledgeID)
		}
	}
	return out
}

func (r *governanceIndexRecorder) chunks() []backend.IndexChunk {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]backend.IndexChunk, len(r.indexed))
	copy(out, r.indexed)
	return out
}

func (r *governanceIndexRecorder) deletedIDs() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]string, len(r.deleted))
	copy(out, r.deleted)
	return out
}

func (r *governanceIndexRecorder) has(id string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.present[id]
}

func (r *governanceIndexRecorder) presentIDs() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]string, 0, len(r.present))
	for id := range r.present {
		out = append(out, id)
	}
	return out
}

// governanceLLM is a controllable OpenAI-compatible fake. It routes responses
// by the system prompt so one server can answer distillation, taxonomy and
// conflict-resolution calls deterministically.
type governanceLLM struct {
	mu            sync.Mutex
	distillReply  string
	taxonomyReply string
	conflictReply string
	calls         []string
}

func governanceDistillReply(summary string) string {
	b, _ := json.Marshal(map[string]any{
		"reusable":            true,
		"reusable_confidence": 0.95,
		"reason":              "reusable convention",
		"title":               "Weekly deployment checklist",
		"summary":             summary,
		"confidence":          0.9,
	})
	return string(b)
}

func governanceConflictReply(conflict bool, resolution string, confidence float64, reason string) string {
	b, _ := json.Marshal(map[string]any{
		"conflict":   conflict,
		"resolution": resolution,
		"confidence": confidence,
		"reason":     reason,
	})
	return string(b)
}

func newGovernanceLLM(t *testing.T, g *governanceLLM) *httptest.Server {
	t.Helper()
	defaultTaxonomy := `{"project_id":"proj","knowledge_domain":"delivery","confidence":0.9,"reason":"existing scope","is_new_project":false,"is_new_knowledge_domain":false}`
	defaultConflict := governanceConflictReply(false, "", 0, "no contradiction")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Messages []struct {
				Role    string `json:"role"`
				Content string `json:"content"`
			} `json:"messages"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		system := ""
		if len(req.Messages) > 0 {
			system = req.Messages[0].Content
		}
		g.mu.Lock()
		var reply string
		switch {
		case strings.Contains(system, "You decide whether two shared-memory"):
			g.calls = append(g.calls, "conflict")
			reply = g.conflictReply
			if reply == "" {
				reply = defaultConflict
			}
		case strings.Contains(system, "You distill an agent turn"):
			g.calls = append(g.calls, "distill")
			reply = g.distillReply
		case strings.Contains(system, "You classify a knowledge item"):
			g.calls = append(g.calls, "taxonomy")
			reply = g.taxonomyReply
			if reply == "" {
				reply = defaultTaxonomy
			}
		default:
			g.calls = append(g.calls, "unknown")
			reply = g.distillReply
		}
		g.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{{"message": map[string]string{"content": reply}}},
			"usage":   map[string]int{"total_tokens": 12},
		})
	}))
	t.Cleanup(srv.Close)
	return srv
}

func (g *governanceLLM) callCount(kind string) int {
	g.mu.Lock()
	defer g.mu.Unlock()
	n := 0
	for _, c := range g.calls {
		if c == kind {
			n++
		}
	}
	return n
}

// governanceConfigureConflict sets conflict/dedup thresholds so the seeded
// existing/candidate summaries are similar enough to conflict but not close
// enough to be deduplicated before conflict detection runs.
func governanceConfigureConflict(t *testing.T, s *Service, existingSummary, candidateSummary string, llmResolve bool) {
	t.Helper()
	sim := search.CosineSimilarity(s.Embedder.Embed(existingSummary), s.Embedder.Embed(candidateSummary))
	if sim <= 0.02 || sim >= 0.98 {
		t.Fatalf("test summaries need moderate cosine similarity, got %v", sim)
	}
	cfg := DefaultGovernanceConfig()
	cfg.LLMConflictResolution = llmResolve
	cfg.ConflictSimilarity = sim / 2
	cfg.DedupThreshold = sim + (1-sim)/2
	if _, err := s.SaveGovernanceConfig(context.Background(), cfg, "test"); err != nil {
		t.Fatalf("save governance config: %v", err)
	}
}

// seedCoverageKnowledge writes one knowledge item plus an embedded chunk
// directly through the store so tests control status, validity and observation
// deadlines deterministically.
func seedCoverageKnowledge(t *testing.T, s *Service, k domain.Knowledge) domain.Knowledge {
	t.Helper()
	ctx := context.Background()
	if k.ID == "" {
		k.ID = domain.NewID("k")
	}
	if k.NodeID == "" {
		k.NodeID = k.ID
	}
	if k.Title == "" {
		k.Title = "title " + k.ID
	}
	if k.Version == 0 {
		k.Version = 1
	}
	if k.CreatedAt == "" {
		now := domain.Now()
		k.CreatedAt, k.UpdatedAt = now, now
	}
	vec64 := s.Embedder.Embed(k.Summary)
	vec := make([]float32, len(vec64))
	for i, f := range vec64 {
		vec[i] = float32(f)
	}
	ch := domain.KnowledgeChunk{ID: k.ID + "_c", KnowledgeID: k.ID, Content: k.Summary, ContentHash: "hash-" + k.ID, Embedding: vec, ACLPolicyID: k.ACLPolicyID}
	if err := s.St.SaveKnowledgeBundle(ctx, k, []domain.KnowledgeChunk{ch}, nil, "test"); err != nil {
		t.Fatalf("seed knowledge %s: %v", k.ID, err)
	}
	return k
}

// setupGovernanceDistillation builds a service with a controllable LLM and
// (when existingSummary is non-empty) a similar active knowledge item plus
// governance thresholds that make the distilled candidate conflict with it.
func setupGovernanceDistillation(t *testing.T, existingSummary, candidateSummary string, llmResolve bool, conflictReply string) (*Service, *store.Store, string, *governanceIndexRecorder, *governanceLLM) {
	t.Helper()
	s, st, acl := testService(t)
	fake := &governanceIndexRecorder{}
	s.Search = fake
	g := &governanceLLM{distillReply: governanceDistillReply(candidateSummary), conflictReply: conflictReply}
	s.LLM = llm.NewClient(llm.Config{APIBase: newGovernanceLLM(t, g).URL})
	if existingSummary != "" {
		seedCoverageKnowledge(t, s, domain.Knowledge{ID: "k_existing_gov", Title: "Existing deployment rule", Summary: existingSummary, ProjectID: "proj", KnowledgeDomain: "delivery", ACLPolicyID: acl, Status: "active", Confidence: 0.9, SourceType: "manual"})
		governanceConfigureConflict(t, s, existingSummary, candidateSummary, llmResolve)
	}
	return s, st, acl, fake, g
}

func runGovernanceDistillation(t *testing.T, s *Service, st *store.Store, acl, keyID, sessionID string) domain.Knowledge {
	t.Helper()
	ctx := context.Background()
	insertTestAPIKey(t, st, keyID, acl)
	task := insertDistillTaskForTest(t, st, sessionID, 1, keyID, acl, "pending")
	if err := s.ProcessDistillationTask(ctx, task.ID); err != nil {
		t.Fatalf("ProcessDistillationTask: %v", err)
	}
	all, err := st.ListAllKnowledge(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var candidate *domain.Knowledge
	for i := range all {
		if all[i].ID != "k_existing_gov" {
			candidate = &all[i]
		}
	}
	if candidate == nil {
		t.Fatal("distillation did not create a candidate knowledge item")
	}
	return *candidate
}

func assertDistillFinalized(t *testing.T, st *store.Store, sessionID, taskID string, seq int) {
	t.Helper()
	ctx := context.Background()
	task, err := st.GetDistillationTask(ctx, taskID)
	if err != nil {
		t.Fatal(err)
	}
	if task.Status != "done" {
		t.Fatalf("task status = %q, want done", task.Status)
	}
	turn, err := st.GetTurnConclusionBySessionSeq(ctx, sessionID, seq)
	if err != nil {
		t.Fatal(err)
	}
	if turn.Status != "distilled" {
		t.Fatalf("turn status = %q, want distilled", turn.Status)
	}
	state, ok, err := st.GetSessionState(ctx, sessionID)
	if err != nil || !ok || state.LastDistilledTurn != seq {
		t.Fatalf("watermark = %+v ok=%v err=%v, want %d", state, ok, err, seq)
	}
}

func countTicketsFor(t *testing.T, st *store.Store, status, knowledgeID, kind string) int {
	t.Helper()
	tickets, err := st.ListDecisionTickets(context.Background(), status, 200)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, tk := range tickets {
		if tk.KnowledgeID == knowledgeID && (kind == "" || tk.Kind == kind) {
			n++
		}
	}
	return n
}

func auditHas(t *testing.T, st *store.Store, action, resourceID string) bool {
	t.Helper()
	events, err := st.ListAudit(context.Background(), 500, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range events {
		if e.Action == action && e.ResourceID == resourceID {
			return true
		}
	}
	return false
}

func TestDistillationAutoPublishesWithoutConflict(t *testing.T) {
	ctx := context.Background()
	s, st, acl, fake, _ := setupGovernanceDistillation(t, "", govCandidateSummary, true, "")
	insertTestAPIKey(t, st, "key_gov_publish", acl)
	task := insertDistillTaskForTest(t, st, "sess-gov-publish", 1, "key_gov_publish", acl, "pending")
	if err := s.ProcessDistillationTask(ctx, task.ID); err != nil {
		t.Fatalf("ProcessDistillationTask: %v", err)
	}
	all, err := st.ListAllKnowledge(ctx)
	if err != nil || len(all) != 1 {
		t.Fatalf("knowledge rows = %d err=%v, want 1", len(all), err)
	}
	if all[0].Status != "active" {
		t.Fatalf("status = %q, want active", all[0].Status)
	}
	if ids := fake.indexedKnowledgeIDs(); len(ids) != 1 || ids[0] != all[0].ID {
		t.Fatalf("indexed ids = %v, want [%s]", ids, all[0].ID)
	}
	if s.Wiki != nil {
		if _, _, err := s.Wiki.Read(all[0].ID); err != nil {
			t.Fatalf("auto-published knowledge missing from wiki: %v", err)
		}
	}
	conflicts, _ := st.ListKnowledgeConflicts(ctx, nil, 50)
	if len(conflicts) != 0 {
		t.Fatalf("unexpected conflicts: %+v", conflicts)
	}
	if n := countTicketsFor(t, st, "open", all[0].ID, ""); n != 0 {
		t.Fatalf("unexpected open tickets: %d", n)
	}
	assertDistillFinalized(t, st, "sess-gov-publish", task.ID, 1)
}

func TestDistillationOpenConflictStaysProvisional(t *testing.T) {
	ctx := context.Background()
	s, st, acl, fake, g := setupGovernanceDistillation(t, govExistingSummary, govCandidateSummary, false, "")
	insertTestAPIKey(t, st, "key_gov_open", acl)
	task := insertDistillTaskForTest(t, st, "sess-gov-open", 1, "key_gov_open", acl, "pending")
	if err := s.ProcessDistillationTask(ctx, task.ID); err != nil {
		t.Fatalf("ProcessDistillationTask: %v", err)
	}
	all, err := st.ListAllKnowledge(ctx)
	if err != nil || len(all) != 2 {
		t.Fatalf("knowledge rows = %d err=%v, want 2", len(all), err)
	}
	var cand *domain.Knowledge
	for i := range all {
		if all[i].ID != "k_existing_gov" {
			cand = &all[i]
		}
	}
	if cand == nil {
		t.Fatal("candidate knowledge not found")
	}
	if cand.Status != "provisional" {
		t.Fatalf("candidate status = %q, want provisional", cand.Status)
	}
	if ids := fake.indexedKnowledgeIDs(); len(ids) != 0 {
		t.Fatalf("conflict-held candidate must not be indexed, got %v", ids)
	}
	if s.Wiki != nil {
		if _, _, err := s.Wiki.Read(cand.ID); err == nil {
			t.Fatal("conflict-held candidate must not be published to wiki")
		}
	}
	conflicts, err := st.ListKnowledgeConflicts(ctx, []string{"open"}, 50)
	if err != nil {
		t.Fatal(err)
	}
	if len(conflicts) != 1 || conflicts[0].KnowledgeID != cand.ID || conflicts[0].OtherKnowledgeID != "k_existing_gov" || conflicts[0].DecisionTicketID == "" {
		t.Fatalf("open conflict wrong: %+v", conflicts)
	}
	if n := countTicketsFor(t, st, "open", cand.ID, "conflict"); n != 1 {
		t.Fatalf("open conflict tickets = %d, want 1", n)
	}
	if g.callCount("conflict") != 0 {
		t.Fatalf("LLM conflict resolution should be disabled in this scenario, got %d calls", g.callCount("conflict"))
	}
	if !auditHas(t, st, "knowledge_conflict", cand.ID) {
		t.Fatal("expected knowledge_conflict audit for held candidate")
	}
	if !auditHas(t, st, "knowledge_distilled", cand.ID) {
		t.Fatal("expected knowledge_distilled audit for held candidate")
	}
	assertDistillFinalized(t, st, "sess-gov-open", task.ID, 1)
}

func TestDistillationResolvedKeepOldRejectsCandidate(t *testing.T) {
	ctx := context.Background()
	keepOld := governanceConflictReply(true, "keep_old", 0.95, "existing rule is authoritative")
	s, st, acl, fake, g := setupGovernanceDistillation(t, govExistingSummary, govCandidateSummary, true, keepOld)
	insertTestAPIKey(t, st, "key_gov_keepold", acl)
	task := insertDistillTaskForTest(t, st, "sess-gov-keepold", 1, "key_gov_keepold", acl, "pending")
	if err := s.ProcessDistillationTask(ctx, task.ID); err != nil {
		t.Fatalf("ProcessDistillationTask: %v", err)
	}
	if g.callCount("conflict") == 0 {
		t.Fatal("expected conflict classifier to be invoked")
	}
	all, err := st.ListAllKnowledge(ctx)
	if err != nil || len(all) != 2 {
		t.Fatalf("knowledge rows = %d err=%v, want 2", len(all), err)
	}
	var cand *domain.Knowledge
	for i := range all {
		if all[i].ID != "k_existing_gov" {
			cand = &all[i]
		}
	}
	if cand == nil || cand.Status != "rejected" {
		t.Fatalf("candidate = %+v, want rejected", cand)
	}
	if ids := fake.indexedKnowledgeIDs(); len(ids) != 0 {
		t.Fatalf("keep_old-rejected candidate must not be indexed, got %v", ids)
	}
	if s.Wiki != nil {
		if _, _, err := s.Wiki.Read(cand.ID); err == nil {
			t.Fatal("keep_old-rejected candidate must not be published to wiki")
		}
	}
	conflicts, err := st.ListKnowledgeConflicts(ctx, nil, 50)
	if err != nil || len(conflicts) != 1 {
		t.Fatalf("conflicts = %+v err=%v, want 1", conflicts, err)
	}
	if conflicts[0].Status != "resolved" || conflicts[0].Resolution != "keep_old" || conflicts[0].KnowledgeID != cand.ID {
		t.Fatalf("resolved conflict wrong: %+v", conflicts[0])
	}
	open, _ := st.ListKnowledgeConflicts(ctx, []string{"open"}, 50)
	if len(open) != 0 {
		t.Fatalf("unexpected open conflicts: %+v", open)
	}
	if n := countTicketsFor(t, st, "open", cand.ID, "conflict"); n != 0 {
		t.Fatalf("auto-resolved keep_old should not leave open conflict tickets, got %d", n)
	}
	if !auditHas(t, st, "conflict_llm_resolved", conflicts[0].ID) {
		t.Fatal("expected conflict_llm_resolved audit")
	}
	assertDistillFinalized(t, st, "sess-gov-keepold", task.ID, 1)
}

func TestPromoteObservationsRespectsOpenConflict(t *testing.T) {
	ctx := context.Background()
	s, st, acl := testService(t)
	fake := &governanceIndexRecorder{}
	s.Search = fake
	seedCoverageKnowledge(t, s, domain.Knowledge{ID: "k_existing_gov", Title: "Existing deployment rule", Summary: govExistingSummary, ProjectID: "proj", KnowledgeDomain: "delivery", ACLPolicyID: acl, Status: "active", Confidence: 0.9, SourceType: "manual"})
	due := time.Now().UTC().Add(-time.Hour).Format(time.RFC3339Nano)
	seedCoverageKnowledge(t, s, domain.Knowledge{ID: "k_promo_open", Title: "Observed deployment rule", Summary: govCandidateSummary, ProjectID: "proj", KnowledgeDomain: "delivery", ACLPolicyID: acl, Status: "observed", Confidence: 0.9, SourceType: "hybrid", ObservationUntil: &due})
	governanceConfigureConflict(t, s, govExistingSummary, govCandidateSummary, false)

	n, err := s.PromoteObservations(ctx)
	if err != nil || n != 0 {
		t.Fatalf("PromoteObservations = %d, %v; want 0, nil", n, err)
	}
	got, err := st.GetKnowledge(ctx, "k_promo_open")
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "provisional" {
		t.Fatalf("promoted candidate status = %q, want provisional", got.Status)
	}
	if got.ObservationUntil != nil {
		t.Fatalf("held candidate observation deadline = %v, want cleared", *got.ObservationUntil)
	}
	if ids := fake.indexedKnowledgeIDs(); len(ids) != 0 {
		t.Fatalf("conflict-held promotion must not index, got %v", ids)
	}
	if s.Wiki != nil {
		if _, _, err := s.Wiki.Read("k_promo_open"); err == nil {
			t.Fatal("conflict-held promotion must not publish to wiki")
		}
	}
	conflicts, _ := st.ListKnowledgeConflicts(ctx, []string{"open"}, 50)
	if len(conflicts) != 1 || conflicts[0].KnowledgeID != "k_promo_open" || conflicts[0].OtherKnowledgeID != "k_existing_gov" {
		t.Fatalf("open conflicts = %+v", conflicts)
	}
	if n := countTicketsFor(t, st, "open", "k_promo_open", "conflict"); n != 1 {
		t.Fatalf("open conflict tickets = %d, want 1", n)
	}
	if !auditHas(t, st, "knowledge_conflict", "k_promo_open") {
		t.Fatal("expected knowledge_conflict audit for promotion hold")
	}

	// Re-running promotion must not create duplicate conflicts or tickets.
	if n, err := s.PromoteObservations(ctx); err != nil || n != 0 {
		t.Fatalf("second PromoteObservations = %d, %v; want 0, nil", n, err)
	}
	if all, _ := st.ListKnowledgeConflicts(ctx, nil, 50); len(all) != 1 {
		t.Fatalf("conflict rows = %d, want 1 after re-run", len(all))
	}
	if n := countTicketsFor(t, st, "open", "k_promo_open", "conflict"); n != 1 {
		t.Fatalf("open conflict tickets after re-run = %d, want 1", n)
	}
}

func TestPromoteObservationsPublishesWithoutConflict(t *testing.T) {
	ctx := context.Background()
	s, st, acl := testService(t)
	fake := &governanceIndexRecorder{}
	s.Search = fake
	due := time.Now().UTC().Add(-time.Hour).Format(time.RFC3339Nano)
	seedCoverageKnowledge(t, s, domain.Knowledge{ID: "k_promo_ok", Title: "Unique observation", Summary: "Canary release cadence stays weekly for the payments service.", ProjectID: "proj", KnowledgeDomain: "delivery", ACLPolicyID: acl, Status: "observed", Confidence: 0.9, SourceType: "hybrid", ObservationUntil: &due})

	n, err := s.PromoteObservations(ctx)
	if err != nil || n != 1 {
		t.Fatalf("PromoteObservations = %d, %v; want 1, nil", n, err)
	}
	got, _ := st.GetKnowledge(ctx, "k_promo_ok")
	if got.Status != "active" {
		t.Fatalf("promoted status = %q, want active", got.Status)
	}
	if got.ObservationUntil != nil {
		t.Fatalf("promoted observation deadline = %v, want cleared", *got.ObservationUntil)
	}
	if ids := fake.indexedKnowledgeIDs(); len(ids) != 1 || ids[0] != "k_promo_ok" {
		t.Fatalf("indexed ids = %v, want [k_promo_ok]", ids)
	}
	if s.Wiki != nil {
		if _, _, err := s.Wiki.Read("k_promo_ok"); err != nil {
			t.Fatalf("promoted knowledge missing from wiki: %v", err)
		}
	}
	if !auditHas(t, st, "knowledge_promoted", "k_promo_ok") {
		t.Fatal("expected knowledge_promoted audit")
	}
}

func TestDecideKnowledgeApproveRespectsConflictWithoutDuplicateTickets(t *testing.T) {
	ctx := context.Background()
	s, st, acl, fake, _ := setupGovernanceDistillation(t, govExistingSummary, govCandidateSummary, false, "")
	candidate := runGovernanceDistillation(t, s, st, acl, "key_gov_approve", "sess-gov-approve")
	if candidate.Status != "provisional" {
		t.Fatalf("precondition: candidate status = %q, want provisional", candidate.Status)
	}
	beforeConflicts, _ := st.ListKnowledgeConflicts(ctx, nil, 50)
	if len(beforeConflicts) != 1 {
		t.Fatalf("precondition: conflicts = %d, want 1", len(beforeConflicts))
	}

	for i := 0; i < 2; i++ {
		if err := s.DecideKnowledge(ctx, candidate.ID, "", "approve", "admin", "attempt approve"); err != nil {
			t.Fatalf("DecideKnowledge approve #%d: %v", i+1, err)
		}
	}
	got, err := st.GetKnowledge(ctx, candidate.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "provisional" {
		t.Fatalf("conflicting candidate status = %q, want provisional", got.Status)
	}
	if ids := fake.indexedKnowledgeIDs(); len(ids) != 0 {
		t.Fatalf("blocked approval must not index, got %v", ids)
	}
	conflicts, _ := st.ListKnowledgeConflicts(ctx, nil, 50)
	if len(conflicts) != 1 {
		t.Fatalf("conflict rows = %d, want 1 (no duplicates)", len(conflicts))
	}
	if n := countTicketsFor(t, st, "open", candidate.ID, "conflict"); n != 1 {
		t.Fatalf("open conflict tickets = %d, want 1 (no duplicates)", n)
	}
	totalTickets, _ := st.ListDecisionTickets(ctx, "", 200)
	if len(totalTickets) != 1 {
		t.Fatalf("total tickets = %d, want 1 (no duplicates): %+v", len(totalTickets), totalTickets)
	}
}

func TestDecideKnowledgeApproveWithoutConflictPublishes(t *testing.T) {
	ctx := context.Background()
	s, st, acl := testService(t)
	fake := &governanceIndexRecorder{}
	s.Search = fake
	seedCoverageKnowledge(t, s, domain.Knowledge{ID: "k_approve_ok", Title: "Clean candidate", Summary: "Incident retrospectives are scheduled within two business days.", ProjectID: "proj", KnowledgeDomain: "delivery", ACLPolicyID: acl, Status: "provisional", Confidence: 0.9, SourceType: "manual"})
	ticket := domain.DecisionTicket{ID: domain.NewID("ticket"), KnowledgeID: "k_approve_ok", Kind: "quality_gate", Reason: "manual review", Status: "open", CreatedBy: "system", CreatedAt: domain.Now()}
	if err := st.CreateDecisionTicket(ctx, ticket); err != nil {
		t.Fatal(err)
	}
	if err := s.DecideKnowledge(ctx, "k_approve_ok", ticket.ID, "approve", "admin", "looks good"); err != nil {
		t.Fatalf("DecideKnowledge approve: %v", err)
	}
	got, _ := st.GetKnowledge(ctx, "k_approve_ok")
	if got.Status != "active" {
		t.Fatalf("approved status = %q, want active", got.Status)
	}
	if ids := fake.indexedKnowledgeIDs(); len(ids) != 1 || ids[0] != "k_approve_ok" {
		t.Fatalf("indexed ids = %v, want [k_approve_ok]", ids)
	}
	decided, err := st.GetDecisionTicket(ctx, ticket.ID)
	if err != nil {
		t.Fatal(err)
	}
	if decided.Status != "approved" {
		t.Fatalf("ticket status = %q, want approved", decided.Status)
	}
	if s.Wiki != nil {
		if _, _, err := s.Wiki.Read("k_approve_ok"); err != nil {
			t.Fatalf("approved knowledge missing from wiki: %v", err)
		}
	}
}

func TestResolveConflictKeepNewPublishesWithoutDuplicateTicket(t *testing.T) {
	ctx := context.Background()
	s, st, acl, fake, _ := setupGovernanceDistillation(t, govExistingSummary, govCandidateSummary, false, "")
	candidate := runGovernanceDistillation(t, s, st, acl, "key_gov_keepnew", "sess-gov-keepnew")
	conflicts, _ := st.ListKnowledgeConflicts(ctx, []string{"open"}, 50)
	if len(conflicts) != 1 {
		t.Fatalf("precondition: open conflicts = %d, want 1", len(conflicts))
	}
	ticketID := conflicts[0].DecisionTicketID
	if _, err := s.ResolveConflict(ctx, conflicts[0].ID, "keep_new", "new rule wins", "admin"); err != nil {
		t.Fatalf("ResolveConflict keep_new: %v", err)
	}
	got, _ := st.GetKnowledge(ctx, candidate.ID)
	if got.Status != "active" {
		t.Fatalf("keep_new candidate status = %q, want active", got.Status)
	}
	old, _ := st.GetKnowledge(ctx, "k_existing_gov")
	if old.Status != "superseded" {
		t.Fatalf("keep_new other status = %q, want superseded", old.Status)
	}
	if ids := fake.indexedKnowledgeIDs(); len(ids) != 1 || ids[0] != candidate.ID {
		t.Fatalf("indexed ids = %v, want [%s]", ids, candidate.ID)
	}
	deleted := fake.deletedIDs()
	foundOld := false
	for _, id := range deleted {
		if id == "k_existing_gov" {
			foundOld = true
		}
	}
	if !foundOld {
		t.Fatalf("superseded knowledge not removed from index: %v", deleted)
	}
	resolved, _ := st.GetKnowledgeConflict(ctx, conflicts[0].ID)
	if resolved.Status != "resolved" || resolved.Resolution != "keep_new" {
		t.Fatalf("resolved conflict = %+v", resolved)
	}
	ticket, _ := st.GetDecisionTicket(ctx, ticketID)
	if ticket.Status != "approved" {
		t.Fatalf("conflict ticket status = %q, want approved", ticket.Status)
	}
	if all, _ := st.ListKnowledgeConflicts(ctx, nil, 50); len(all) != 1 {
		t.Fatalf("conflict rows = %d, want 1 (no duplicate)", len(all))
	}
	if n := countTicketsFor(t, st, "open", candidate.ID, "conflict"); n != 0 {
		t.Fatalf("open conflict tickets = %d, want 0", n)
	}
	total, _ := st.ListDecisionTickets(ctx, "", 200)
	if len(total) != 1 {
		t.Fatalf("total tickets = %d, want 1 (no duplicate): %+v", len(total), total)
	}
}

func TestDetectConflictsIsIdempotent(t *testing.T) {
	ctx := context.Background()
	s, st, acl := testService(t)
	seedCoverageKnowledge(t, s, domain.Knowledge{ID: "k_existing_gov", Title: "Existing deployment rule", Summary: govExistingSummary, ProjectID: "proj", KnowledgeDomain: "delivery", ACLPolicyID: acl, Status: "active", Confidence: 0.9, SourceType: "manual"})
	candidate := seedCoverageKnowledge(t, s, domain.Knowledge{ID: "k_dup_check", Title: "Candidate deployment rule", Summary: govCandidateSummary, ProjectID: "proj", KnowledgeDomain: "delivery", ACLPolicyID: acl, Status: "provisional", Confidence: 0.9, SourceType: "manual"})
	governanceConfigureConflict(t, s, govExistingSummary, govCandidateSummary, false)
	vec := s.Embedder.Embed(candidate.Summary)
	for i := 0; i < 2; i++ {
		open, rejected, err := s.DetectConflicts(ctx, candidate, vec, "test")
		if err != nil || rejected || open != 1 {
			t.Fatalf("DetectConflicts #%d = open=%d rejected=%v err=%v; want 1,false,nil", i+1, open, rejected, err)
		}
	}
	conflicts, _ := st.ListKnowledgeConflicts(ctx, []string{"open"}, 50)
	if len(conflicts) != 1 {
		t.Fatalf("conflict rows = %d, want 1", len(conflicts))
	}
	if n := countTicketsFor(t, st, "open", candidate.ID, "conflict"); n != 1 {
		t.Fatalf("open conflict tickets = %d, want 1", n)
	}
}

func TestDecideKnowledgeRejectDeletesIndexRows(t *testing.T) {
	ctx := context.Background()
	s, st, acl := testService(t)
	fake := &governanceIndexRecorder{}
	s.Search = fake
	seedCoverageKnowledge(t, s, domain.Knowledge{ID: "k_reject_index", Title: "Rejected candidate", Summary: "A provisional note that should be rejected and unindexed.", ProjectID: "proj", KnowledgeDomain: "delivery", ACLPolicyID: acl, Status: "provisional", Confidence: 0.9, SourceType: "manual"})
	fake.markIndexed("k_reject_index")
	ticket := domain.DecisionTicket{ID: domain.NewID("ticket"), KnowledgeID: "k_reject_index", Kind: "quality_gate", Reason: "manual review", Status: "open", CreatedBy: "system", CreatedAt: domain.Now()}
	if err := st.CreateDecisionTicket(ctx, ticket); err != nil {
		t.Fatal(err)
	}
	if err := s.DecideKnowledge(ctx, "k_reject_index", ticket.ID, "reject", "admin", "not reliable"); err != nil {
		t.Fatalf("DecideKnowledge reject: %v", err)
	}
	got, _ := st.GetKnowledge(ctx, "k_reject_index")
	if got.Status != "rejected" {
		t.Fatalf("status = %q, want rejected", got.Status)
	}
	if fake.has("k_reject_index") {
		t.Fatal("rejected knowledge still present in search index")
	}
	found := false
	for _, id := range fake.deletedIDs() {
		if id == "k_reject_index" {
			found = true
		}
	}
	if !found {
		t.Fatalf("reject did not call DeleteKnowledge for candidate, deleted=%v", fake.deletedIDs())
	}
	decided, _ := st.GetDecisionTicket(ctx, ticket.ID)
	if decided.Status != "rejected" {
		t.Fatalf("ticket status = %q, want rejected", decided.Status)
	}
}

func TestReconcileIndexPurgesStaleAndKeepsSearchable(t *testing.T) {
	ctx := context.Background()
	s, _, acl := testService(t)
	fake := &governanceIndexRecorder{}
	s.Search = fake
	past := time.Now().UTC().Add(-time.Hour).Format(time.RFC3339Nano)
	future := time.Now().UTC().Add(time.Hour).Format(time.RFC3339Nano)
	invalid := "not-a-timestamp"
	fixtures := []domain.Knowledge{
		{ID: "k_rec_active", Summary: "Reconcile active searchable knowledge.", Status: "active"},
		{ID: "k_rec_provisional", Summary: "Reconcile provisional searchable knowledge.", Status: "provisional", ValidTo: &future},
		{ID: "k_rec_rejected", Summary: "Reconcile rejected knowledge.", Status: "rejected"},
		{ID: "k_rec_expired", Summary: "Reconcile expired knowledge.", Status: "expired"},
		{ID: "k_rec_superseded", Summary: "Reconcile superseded knowledge.", Status: "superseded"},
		{ID: "k_rec_observed", Summary: "Reconcile observed knowledge.", Status: "observed"},
		{ID: "k_rec_deleted", Summary: "Reconcile deleted knowledge.", Status: "deleted"},
		{ID: "k_rec_active_past", Summary: "Reconcile active past valid_to.", Status: "active", ValidTo: &past},
		{ID: "k_rec_active_invalid", Summary: "Reconcile active invalid valid_to.", Status: "active", ValidTo: &invalid},
		{ID: "k_rec_prov_past", Summary: "Reconcile provisional past valid_to.", Status: "provisional", ValidTo: &past},
	}
	staleIDs := []string{"k_rec_rejected", "k_rec_expired", "k_rec_superseded", "k_rec_observed", "k_rec_deleted", "k_rec_active_past", "k_rec_active_invalid", "k_rec_prov_past"}
	allIDs := []string{}
	for _, f := range fixtures {
		f.ProjectID = "proj"
		f.KnowledgeDomain = "delivery"
		f.ACLPolicyID = acl
		f.Confidence = 0.9
		f.SourceType = "manual"
		seedCoverageKnowledge(t, s, f)
		allIDs = append(allIDs, f.ID)
	}
	fake.markIndexed(allIDs...)

	n, err := s.ReconcileIndex(ctx)
	if err != nil {
		t.Fatalf("ReconcileIndex: %v", err)
	}
	if n != 1 {
		t.Fatalf("ReconcileIndex indexed %d, want 1 (only active searchable)", n)
	}
	indexedIDs := fake.indexedKnowledgeIDs()
	if len(indexedIDs) != 1 || indexedIDs[0] != "k_rec_active" {
		t.Fatalf("indexed ids = %v, want [k_rec_active]", indexedIDs)
	}
	if !fake.has("k_rec_active") {
		t.Fatal("active searchable knowledge missing from index after reconcile")
	}
	if !fake.has("k_rec_provisional") {
		t.Fatal("valid provisional knowledge must not be purged from the index")
	}
	deleted := map[string]bool{}
	for _, id := range fake.deletedIDs() {
		deleted[id] = true
	}
	for _, id := range staleIDs {
		if !deleted[id] {
			t.Fatalf("stale knowledge %s was not passed to DeleteKnowledge (deleted=%v)", id, fake.deletedIDs())
		}
		if fake.has(id) {
			t.Fatalf("stale knowledge %s still present in index after reconcile", id)
		}
	}
	for _, keep := range []string{"k_rec_active", "k_rec_provisional"} {
		if deleted[keep] {
			t.Fatalf("searchable knowledge %s was purged by reconcile", keep)
		}
	}
	// Only the active item's chunk may be (re)indexed; provisional is left as-is.
	if chunks := fake.chunks(); len(chunks) != 1 || chunks[0].KnowledgeID != "k_rec_active" {
		t.Fatalf("reconcile chunks = %+v, want only k_rec_active", chunks)
	}
}
