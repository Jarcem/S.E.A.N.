package service

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Jarcem/SEAN/internal/backend"
	"github.com/Jarcem/SEAN/internal/domain"
	"github.com/Jarcem/SEAN/internal/llm"
	"github.com/Jarcem/SEAN/internal/store"
	"github.com/Jarcem/SEAN/internal/wiki"
)

// wikiSearchRecorder is a controllable SearchBackend that records index/delete
// calls so patch apply/rollback/compensation tests can assert index sync.
type wikiSearchRecorder struct {
	mu         sync.Mutex
	indexed    []backend.IndexChunk
	deleted    []string
	failIndex  bool
	failDelete bool
}

func (f *wikiSearchRecorder) Index(ctx context.Context, chunks []backend.IndexChunk) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failIndex {
		return errors.New("search index unavailable")
	}
	f.indexed = append(f.indexed, chunks...)
	return nil
}

func (f *wikiSearchRecorder) Search(ctx context.Context, query backend.SearchQuery) ([]backend.SearchHit, error) {
	return nil, nil
}

func (f *wikiSearchRecorder) DeleteKnowledge(ctx context.Context, knowledgeIDs []string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failDelete {
		return errors.New("search index delete unavailable")
	}
	f.deleted = append(f.deleted, knowledgeIDs...)
	return nil
}

func (f *wikiSearchRecorder) Health(ctx context.Context) error { return nil }

func (f *wikiSearchRecorder) reset() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.indexed = nil
	f.deleted = nil
}

func (f *wikiSearchRecorder) snapshot() ([]backend.IndexChunk, []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]backend.IndexChunk{}, f.indexed...), append([]string{}, f.deleted...)
}

// seedWikiKnowledge inserts one active knowledge item with an embedded chunk
// and optional evidence through the store.
func seedWikiKnowledge(t *testing.T, s *Service, k domain.Knowledge, evidence []domain.Evidence) domain.Knowledge {
	t.Helper()
	ctx := context.Background()
	now := domain.Now()
	if k.ID == "" {
		k.ID = domain.NewID("k")
	}
	if k.NodeID == "" {
		k.NodeID = k.ID
	}
	if k.Title == "" {
		k.Title = "Page " + k.ID
	}
	if k.Status == "" {
		k.Status = "active"
	}
	if k.Confidence == 0 {
		k.Confidence = 0.9
	}
	if k.SourceType == "" {
		k.SourceType = "manual"
	}
	if k.Version == 0 {
		k.Version = 1
	}
	if k.CreatedAt == "" {
		k.CreatedAt = now
	}
	if k.UpdatedAt == "" {
		k.UpdatedAt = k.CreatedAt
	}
	if k.ProjectID == "" {
		k.ProjectID = "proj"
	}
	if k.KnowledgeDomain == "" {
		k.KnowledgeDomain = "delivery"
	}
	chunk := domain.KnowledgeChunk{
		ID: k.ID + "_chunk0", KnowledgeID: k.ID, ChunkIndex: 0,
		Content: k.Summary, ContentHash: sha256Hex([]byte(k.Summary)),
		Embedding: testEmbedF32(s, k.Summary), ACLPolicyID: k.ACLPolicyID,
	}
	for i := range evidence {
		if evidence[i].ID == "" {
			evidence[i].ID = domain.NewID("ev")
		}
		evidence[i].KnowledgeID = k.ID
		if evidence[i].ChunkID == "" {
			evidence[i].ChunkID = chunk.ID
		}
	}
	if err := s.St.SaveKnowledgeBundle(ctx, k, []domain.KnowledgeChunk{chunk}, evidence, "test"); err != nil {
		t.Fatalf("seed knowledge %s: %v", k.ID, err)
	}
	return k
}

func writeWikiPage(t *testing.T, s *Service, nodeID, content string) string {
	t.Helper()
	if s.Wiki == nil {
		t.Fatal("wiki store is not available")
	}
	hash, err := s.Wiki.Write(nodeID, content, map[string]string{"node_id": nodeID})
	if err != nil {
		t.Fatalf("write wiki page %s: %v", nodeID, err)
	}
	return hash
}

func wikiNodeContent(t *testing.T, s *Service, nodeID string) (string, string) {
	t.Helper()
	content, tip, err := s.Wiki.Read(nodeID)
	if err != nil {
		t.Fatalf("read wiki node %s: %v", nodeID, err)
	}
	return content, tip
}

func wikiCommitMeta(t *testing.T, s *Service, nodeID, commit string) map[string]string {
	t.Helper()
	versions, err := s.Wiki.Log(nodeID)
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range versions {
		if v.CommitHash != commit {
			continue
		}
		var meta map[string]string
		if err := json.Unmarshal([]byte(v.Message), &meta); err != nil {
			t.Fatalf("decode wiki meta for %s: %v", commit, err)
		}
		return meta
	}
	t.Fatalf("commit %s not found in log of %s", commit, nodeID)
	return nil
}

func wikiAuditExists(t *testing.T, st *store.Store, action, resourceID string) bool {
	t.Helper()
	events, err := st.ListAudit(context.Background(), 500, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range events {
		if e.Action == action && (resourceID == "" || e.ResourceID == resourceID) {
			return true
		}
	}
	return false
}

func wikiAuditExistsDetail(t *testing.T, st *store.Store, action, detailPart string) bool {
	t.Helper()
	events, err := st.ListAudit(context.Background(), 500, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range events {
		if e.Action == action && strings.Contains(e.Detail, detailPart) {
			return true
		}
	}
	return false
}

type wikiLLMStub struct {
	mu    sync.Mutex
	calls int
	reply func(call int, payload map[string]any) string
}

func newWikiLLMStub(t *testing.T, reply func(call int, payload map[string]any) string) (*httptest.Server, *wikiLLMStub) {
	t.Helper()
	stub := &wikiLLMStub{reply: reply}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Messages []struct {
				Role    string `json:"role"`
				Content string `json:"content"`
			} `json:"messages"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		user := ""
		for _, m := range req.Messages {
			if m.Role == "user" {
				user = m.Content
			}
		}
		var payload map[string]any
		_ = json.Unmarshal([]byte(user), &payload)
		stub.mu.Lock()
		stub.calls++
		call := stub.calls
		stub.mu.Unlock()
		content := stub.reply(call, payload)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{{"message": map[string]string{"content": content}}},
			"usage":   map[string]int{"prompt_tokens": 5, "completion_tokens": 3, "total_tokens": 8},
		})
	}))
	t.Cleanup(srv.Close)
	return srv, stub
}

func wikiDefaultLLMReply(payload map[string]any, overrides map[string]any) string {
	nodeID, _ := payload["node_id"].(string)
	pt, _ := payload["patch_type"].(string)
	title, _ := payload["title"].(string)
	if title == "" {
		title = "Page " + nodeID
	}
	evIDs := []string{}
	if raw, ok := payload["available_evidence_ids"].([]any); ok {
		for _, v := range raw {
			if s, ok := v.(string); ok && s != "" {
				evIDs = append(evIDs, s)
			}
		}
	}
	content := "# " + title + "\n\nLLM " + pt + " content for " + nodeID + ".\n"
	switch pt {
	case domain.WikiPatchConflict:
		content = "# " + title + "\n\nLLM conflict resolution: the latest verified statement takes precedence.\n"
	case domain.WikiPatchMerge:
		content = "# " + title + "\n\nLLM merged canonical page combining all duplicate facts.\n"
	case domain.WikiPatchExpire:
		content = "# " + title + "\n\nLLM expiry notice: this page is past its validity window.\n"
	case domain.WikiPatchLink:
		content = "# " + title + "\n\nLLM linked page body.\n\n## Related links\n- [Linked page](wiki:k_link_peer)\n"
	case domain.WikiPatchCreate:
		content = "# " + title + "\n\nLLM created page from active knowledge.\n"
	}
	out := map[string]any{
		"node_id":          nodeID,
		"op":               pt,
		"proposed_content": content,
		"evidence_ids":     evIDs,
		"confidence":       0.9,
		"reason":           "llm " + pt + " reason",
	}
	for k, v := range overrides {
		out[k] = v
	}
	b, _ := json.Marshal(out)
	return string(b)
}

func wikiReply(overrides map[string]any) func(int, map[string]any) string {
	return func(call int, payload map[string]any) string {
		return wikiDefaultLLMReply(payload, overrides)
	}
}

func installWikiTestPlan(t *testing.T, s *Service, domainName string, mutate func(*WikiMaintenancePlanConfig)) {
	t.Helper()
	plan := DefaultWikiMaintenancePlan(domainName)
	if mutate != nil {
		mutate(&plan)
	}
	if _, err := s.SaveWikiMaintenancePlan(context.Background(), plan, "admin"); err != nil {
		t.Fatalf("save wiki plan: %v", err)
	}
}

// agePendingWikiChanges moves pending wiki_change_event rows behind the
// configured merge window so tests that exercise the maintenance run itself do
// not have to sleep for the default 60 seconds. The dynamic merge-window
// gating itself is covered by dedicated tests.
func agePendingWikiChanges(t *testing.T, st *store.Store) {
	t.Helper()
	cutoff := time.Now().UTC().Add(-2 * time.Minute).Format(time.RFC3339Nano)
	if _, err := st.DB.ExecContext(context.Background(), "UPDATE wiki_change_event SET created_at = ? WHERE consumed_at = ''", cutoff); err != nil {
		t.Fatalf("age pending wiki changes: %v", err)
	}
}

func TestNormalizeWikiPatchTypeAndLists(t *testing.T) {
	cases := map[string]string{
		"":         domain.WikiPatchUpdate,
		"update":   domain.WikiPatchUpdate,
		"UPDATE":   domain.WikiPatchUpdate,
		"Create":   domain.WikiPatchCreate,
		"link":     domain.WikiPatchLink,
		"Correct":  domain.WikiPatchCorrect,
		"conflict": domain.WikiPatchConflict,
		"expire":   domain.WikiPatchExpire,
		"Merge":    domain.WikiPatchMerge,
	}
	for raw, want := range cases {
		got, err := NormalizeWikiPatchType(raw)
		if err != nil || got != want {
			t.Fatalf("NormalizeWikiPatchType(%q) = %q, %v; want %q", raw, got, err, want)
		}
	}
	if _, err := NormalizeWikiPatchType("Delete"); !errors.Is(err, ErrWikiPatchInvalidType) {
		t.Fatalf("invalid patch type error = %v, want ErrWikiPatchInvalidType", err)
	}
	if got := decodeWikiIDList(encodeWikiIDList([]string{"b", "a", "a", " "})); !reflect.DeepEqual(got, []string{"a", "b"}) {
		t.Fatalf("encode/decode id list = %v", got)
	}
	if got := decodeWikiIDList(`["ev_1"]`); !reflect.DeepEqual(got, []string{"ev_1"}) {
		t.Fatalf("decode JSON id list = %v", got)
	}
}

func TestGenerateWikiPatchLLMAllTypes(t *testing.T) {
	ctx := context.Background()
	for _, pt := range []string{domain.WikiPatchCreate, domain.WikiPatchUpdate, domain.WikiPatchLink, domain.WikiPatchCorrect, domain.WikiPatchConflict, domain.WikiPatchExpire, domain.WikiPatchMerge} {
		t.Run(pt, func(t *testing.T) {
			s, st, acl := testService(t)
			s.Search = &wikiSearchRecorder{}
			srv, _ := newWikiLLMStub(t, wikiReply(nil))
			s.LLM = llm.NewClient(llm.Config{APIBase: srv.URL})

			k := seedWikiKnowledge(t, s, domain.Knowledge{
				ID: "k_llm_" + strings.ToLower(pt), NodeID: "k_llm_" + strings.ToLower(pt),
				Title: "LLM page " + pt, Summary: "seed summary for " + pt,
				ProjectID: "proj", KnowledgeDomain: "delivery", ACLPolicyID: acl,
				Status: "active", Confidence: 0.9,
			}, []domain.Evidence{{ID: "ev_" + strings.ToLower(pt), EvidenceType: "manual", RefPath: "test:" + pt, Quote: "seed quote"}})

			switch pt {
			case domain.WikiPatchConflict:
				peer := seedWikiKnowledge(t, s, domain.Knowledge{ID: "k_conflict_peer", Title: "Peer", Summary: "peer statement", ACLPolicyID: acl, Status: "active", Confidence: 0.9}, nil)
				writeWikiPage(t, s, k.NodeID, "# LLM page Conflict\n\nold page\n")
				if err := st.InsertKnowledgeConflict(ctx, domain.KnowledgeConflict{ID: "kc_llm", KnowledgeID: k.ID, OtherKnowledgeID: peer.ID, ProjectID: "proj", KnowledgeDomain: "delivery", ConflictType: "contradiction", DetectedBy: "rule", Status: "open", Reason: "disagree", CreatedAt: domain.Now()}); err != nil {
					t.Fatal(err)
				}
			case domain.WikiPatchMerge:
				older := seedWikiKnowledge(t, s, domain.Knowledge{ID: "k_merge_older", Title: "LLM page Merge", Summary: "older duplicate summary", ACLPolicyID: acl, Status: "active", Confidence: 0.9, CreatedAt: "2026-01-01T00:00:00Z", UpdatedAt: "2026-01-01T00:00:00Z"}, nil)
				writeWikiPage(t, s, older.NodeID, "# LLM page Merge\n\nolder page\n")
				writeWikiPage(t, s, k.NodeID, "# LLM page Merge\n\nnewer page\n")
			case domain.WikiPatchLink:
				peer := seedWikiKnowledge(t, s, domain.Knowledge{ID: "k_link_peer", Title: "Link peer", Summary: "peer page", ACLPolicyID: acl, Status: "active", Confidence: 0.9}, nil)
				writeWikiPage(t, s, k.NodeID, "# LLM page Link\n\nold page\n")
				if err := st.UpsertActivationEdge(ctx, domain.ActivationEdge{SrcID: k.ID, DstID: peer.ID, EdgeType: "explicit_link", Weight: 0.8, Source: "manual", UpdatedAt: domain.Now()}); err != nil {
					t.Fatal(err)
				}
			case domain.WikiPatchExpire:
				past := "2025-01-01T00:00:00Z"
				if _, err := st.DB.ExecContext(ctx, "UPDATE knowledge SET valid_to=? WHERE id=?", past, k.ID); err != nil {
					t.Fatal(err)
				}
				k, _ = st.GetKnowledge(ctx, k.ID)
				writeWikiPage(t, s, k.NodeID, "# LLM page Expire\n\nold page\n")
			case domain.WikiPatchCreate:
				// No wiki page: Create is the missing-node patch type.
			default:
				writeWikiPage(t, s, k.NodeID, "# LLM page "+pt+"\n\nold page\n")
			}

			d, err := s.GenerateWikiPatch(ctx, k.ID, pt, "admin", "run_llm")
			if err != nil {
				t.Fatalf("GenerateWikiPatch(%s): %v", pt, err)
			}
			if d.PatchType != pt {
				t.Fatalf("draft patch_type = %q, want %q", d.PatchType, pt)
			}
			if d.Status != "draft" {
				t.Fatalf("LLM draft status = %q (reason %q), want draft", d.Status, d.Reason)
			}
			if d.DecisionTicketID != "" {
				t.Fatalf("passing LLM draft should not have a decision ticket: %+v", d)
			}
			if !strings.Contains(d.Content, "LLM") {
				t.Fatalf("draft content does not contain LLM output: %q", d.Content)
			}
			if d.Confidence != 0.9 {
				t.Fatalf("draft confidence = %v, want 0.9", d.Confidence)
			}
			if len(decodeWikiIDList(d.EvidenceIDs)) == 0 {
				t.Fatalf("draft evidence ids empty: %q", d.EvidenceIDs)
			}
			if d.RunID != "run_llm" || d.CreatedBy != "admin" {
				t.Fatalf("draft metadata = run %q created_by %q", d.RunID, d.CreatedBy)
			}
			if pt == domain.WikiPatchConflict && d.Target != "k_conflict_peer" {
				t.Fatalf("conflict target = %q, want k_conflict_peer", d.Target)
			}
			if pt == domain.WikiPatchMerge {
				if d.Target != "k_merge_older" {
					t.Fatalf("merge target = %q, want k_merge_older", d.Target)
				}
				if got := decodeWikiIDList(d.MergeTargets); !reflect.DeepEqual(got, []string{k.NodeID}) {
					t.Fatalf("merge targets = %v, want [%s]", got, k.NodeID)
				}
			}
			if !wikiAuditExists(t, st, "wiki_patch_created", d.ID) {
				t.Fatalf("missing wiki_patch_created audit for %s", d.ID)
			}
		})
	}
}

func TestGenerateWikiPatchDeterministicFallbacksAllTypes(t *testing.T) {
	ctx := context.Background()
	for _, pt := range []string{domain.WikiPatchCreate, domain.WikiPatchUpdate, domain.WikiPatchLink, domain.WikiPatchCorrect, domain.WikiPatchConflict, domain.WikiPatchExpire, domain.WikiPatchMerge} {
		t.Run(pt, func(t *testing.T) {
			s, st, acl := testService(t)
			s.Search = &wikiSearchRecorder{}
			// No LLM configured: deterministic fallback must hold for review.
			s.LLM = nil

			k := seedWikiKnowledge(t, s, domain.Knowledge{
				ID: "k_fb_" + strings.ToLower(pt), NodeID: "k_fb_" + strings.ToLower(pt),
				Title: "Fallback page " + pt, Summary: "seed summary for " + pt,
				ProjectID: "proj", KnowledgeDomain: "delivery", ACLPolicyID: acl,
				Status: "active", Confidence: 0.9,
			}, []domain.Evidence{{ID: "ev_fb_" + strings.ToLower(pt), EvidenceType: "manual", RefPath: "test:fb", Quote: "quote fb"}})

			switch pt {
			case domain.WikiPatchConflict:
				peer := seedWikiKnowledge(t, s, domain.Knowledge{ID: "k_fb_conflict_peer", Title: "Peer", Summary: "peer statement", ACLPolicyID: acl, Status: "active", Confidence: 0.9}, nil)
				writeWikiPage(t, s, k.NodeID, "# Fallback page Conflict\n\nold page\n")
				if err := st.InsertKnowledgeConflict(ctx, domain.KnowledgeConflict{ID: "kc_fb", KnowledgeID: k.ID, OtherKnowledgeID: peer.ID, ProjectID: "proj", KnowledgeDomain: "delivery", ConflictType: "contradiction", DetectedBy: "rule", Status: "open", Reason: "disagree", CreatedAt: domain.Now()}); err != nil {
					t.Fatal(err)
				}
			case domain.WikiPatchMerge:
				older := seedWikiKnowledge(t, s, domain.Knowledge{ID: "k_fb_merge_older", Title: "Fallback page Merge", Summary: "older duplicate summary", ACLPolicyID: acl, Status: "active", Confidence: 0.9, CreatedAt: "2026-01-01T00:00:00Z", UpdatedAt: "2026-01-01T00:00:00Z"}, nil)
				writeWikiPage(t, s, older.NodeID, "# Fallback page Merge\n\nolder page\n")
				writeWikiPage(t, s, k.NodeID, "# Fallback page Merge\n\nnewer page\n")
			case domain.WikiPatchLink:
				peer := seedWikiKnowledge(t, s, domain.Knowledge{ID: "k_fb_link_peer", Title: "Link peer", Summary: "peer page", ACLPolicyID: acl, Status: "active", Confidence: 0.9}, nil)
				writeWikiPage(t, s, k.NodeID, "# Fallback page Link\n\nold page\n")
				if err := st.UpsertActivationEdge(ctx, domain.ActivationEdge{SrcID: k.ID, DstID: peer.ID, EdgeType: "explicit_link", Weight: 0.8, Source: "manual", UpdatedAt: domain.Now()}); err != nil {
					t.Fatal(err)
				}
			case domain.WikiPatchCorrect:
				writeWikiPage(t, s, k.NodeID, "# Fallback page Correct\n\nold page\n")
				if err := st.ReplaceSearchFeedback(ctx, "srch_fb", []domain.SearchFeedback{{ID: "sf_fb", KnowledgeID: k.ID, Verdict: "rejected", TaskOutcome: "failed", Note: "outdated statement", Actor: "agent", CreatedAt: domain.Now(), UpdatedAt: domain.Now()}}); err != nil {
					t.Fatal(err)
				}
			case domain.WikiPatchExpire:
				past := "2025-01-01T00:00:00Z"
				if _, err := st.DB.ExecContext(ctx, "UPDATE knowledge SET valid_to=? WHERE id=?", past, k.ID); err != nil {
					t.Fatal(err)
				}
				k, _ = st.GetKnowledge(ctx, k.ID)
				writeWikiPage(t, s, k.NodeID, "# Fallback page Expire\n\nold page\n")
			case domain.WikiPatchCreate:
				// Missing node.
			default:
				writeWikiPage(t, s, k.NodeID, "# Fallback page "+pt+"\n\nold page\n")
			}

			d, err := s.GenerateWikiPatch(ctx, k.ID, pt, "admin", "run_fb")
			if err != nil {
				t.Fatalf("GenerateWikiPatch(%s): %v", pt, err)
			}
			if d.PatchType != pt {
				t.Fatalf("draft patch_type = %q, want %q", d.PatchType, pt)
			}
			if d.Status != "hold" {
				t.Fatalf("deterministic draft status = %q, want hold", d.Status)
			}
			if d.DecisionTicketID == "" {
				t.Fatalf("held draft has no decision ticket: %+v", d)
			}
			ticket, err := st.GetDecisionTicket(ctx, d.DecisionTicketID)
			if err != nil || ticket.Kind != "wiki_maintenance" || ticket.KnowledgeID != k.ID || ticket.Status != "open" {
				t.Fatalf("held draft ticket = %+v err=%v", ticket, err)
			}
			if !wikiAuditExists(t, st, "wiki_draft_held", d.ID) || !wikiAuditExists(t, st, "wiki_patch_created", d.ID) {
				t.Fatalf("missing hold/create audit for %s", d.ID)
			}
			ev := decodeWikiIDList(d.EvidenceIDs)
			if len(ev) == 0 {
				t.Fatalf("deterministic draft has no evidence ids")
			}
			switch pt {
			case domain.WikiPatchCreate, domain.WikiPatchUpdate:
				if !strings.Contains(d.Content, "seed summary for "+pt) {
					t.Fatalf("%s content missing knowledge summary: %q", pt, d.Content)
				}
			case domain.WikiPatchLink:
				if !strings.Contains(d.Content, "## Related links") || !strings.Contains(d.Content, "wiki:k_fb_link_peer") {
					t.Fatalf("Link content missing related links: %q", d.Content)
				}
				if !hasString(ev, "k_fb_link_peer") {
					t.Fatalf("Link evidence missing neighbor: %v", ev)
				}
			case domain.WikiPatchCorrect:
				if !strings.Contains(d.Content, "## Evidence") || !strings.Contains(d.Content, "ev_fb_correct") || !strings.Contains(d.Content, "outdated statement") {
					t.Fatalf("Correct content missing evidence/feedback: %q", d.Content)
				}
			case domain.WikiPatchConflict:
				if !strings.Contains(d.Content, "待补充") || d.Target != "k_fb_conflict_peer" {
					t.Fatalf("Conflict content/target wrong: content=%q target=%q", d.Content, d.Target)
				}
			case domain.WikiPatchExpire:
				if !strings.Contains(d.Content, "已过期") || !strings.Contains(d.Content, "2025-01-01T00:00:00Z") {
					t.Fatalf("Expire content missing expiry marker: %q", d.Content)
				}
			case domain.WikiPatchMerge:
				if d.Target != "k_fb_merge_older" {
					t.Fatalf("Merge target = %q, want k_fb_merge_older", d.Target)
				}
				if got := decodeWikiIDList(d.MergeTargets); !reflect.DeepEqual(got, []string{k.NodeID}) {
					t.Fatalf("Merge targets = %v, want [%s]", got, k.NodeID)
				}
				if !strings.Contains(d.Content, "## Merged from") || !strings.Contains(d.Content, "Fallback page Merge") {
					t.Fatalf("Merge content missing merge section: %q", d.Content)
				}
				if !strings.Contains(d.Content, "older duplicate summary") || !strings.Contains(d.Content, "seed summary for Merge") {
					t.Fatalf("Merge content missing merged facts: %q", d.Content)
				}
			}
			// Nothing is auto-published at generation time.
			if _, exists := s.wikiCurrentContent(k.NodeID); !exists && pt != domain.WikiPatchCreate {
				t.Fatalf("existing wiki node %s disappeared", k.NodeID)
			}
		})
	}
}

func TestGenerateWikiPatchEvidenceValidationRejectsFabrication(t *testing.T) {
	ctx := context.Background()
	s, st, acl := testService(t)
	writeWikiPage(t, s, "k_ev", "# Page\n\nold page\n")
	k := seedWikiKnowledge(t, s, domain.Knowledge{ID: "k_ev", Title: "Evidence page", Summary: "evidence summary", ACLPolicyID: acl, Status: "active", Confidence: 0.9}, []domain.Evidence{{ID: "ev_real", EvidenceType: "manual", RefPath: "test:real", Quote: "real"}})

	srv, stub := newWikiLLMStub(t, func(call int, payload map[string]any) string {
		return wikiDefaultLLMReply(payload, map[string]any{"evidence_ids": []string{"ev_fabricated"}})
	})
	s.LLM = llm.NewClient(llm.Config{APIBase: srv.URL})

	d, err := s.GenerateWikiPatch(ctx, k.ID, domain.WikiPatchUpdate, "admin", "run_ev")
	if err != nil {
		t.Fatal(err)
	}
	if stub.calls != wikiPatchLLMMaxAttempts {
		t.Fatalf("llm calls = %d, want %d retries", stub.calls, wikiPatchLLMMaxAttempts)
	}
	if d.Status != "hold" {
		t.Fatalf("fabricated evidence draft status = %q, want hold", d.Status)
	}
	if d.DecisionTicketID == "" {
		t.Fatal("fabricated evidence did not create a hold ticket")
	}
	if strings.Contains(d.Content, "LLM Update content") {
		t.Fatalf("invalid LLM output leaked into the draft content: %q", d.Content)
	}
	if !strings.Contains(d.Reason, "evidence") {
		t.Fatalf("hold reason does not mention evidence: %q", d.Reason)
	}
	// Deterministic fallback evidence is real, not fabricated.
	for _, id := range decodeWikiIDList(d.EvidenceIDs) {
		if id == "ev_fabricated" {
			t.Fatalf("fabricated evidence id persisted: %q", d.EvidenceIDs)
		}
	}

	// Applying a directly inserted draft with fabricated evidence must be
	// blocked and turned into a held draft with a ticket, without writing.
	tip := writeWikiPage(t, s, k.NodeID, "# Page\n\nold page v2\n")
	now := domain.Now()
	bad := domain.WikiDraft{
		ID: "wd_bad_evidence", KnowledgeID: k.ID, NodeID: k.NodeID,
		Content: "# Evidence page\n\npatched with fake evidence\n", BaseCommit: tip,
		Status: "draft", PatchType: domain.WikiPatchUpdate,
		EvidenceIDs: `["ev_fabricated"]`, Confidence: 0.9,
		CreatedAt: now, UpdatedAt: now,
	}
	if err := st.InsertWikiDraft(ctx, bad); err != nil {
		t.Fatal(err)
	}
	applied, err := s.ApplyWikiDraft(ctx, bad.ID, "admin")
	if !errors.Is(err, ErrWikiPatchEvidence) {
		t.Fatalf("apply bad evidence error = %v, want ErrWikiPatchEvidence", err)
	}
	if applied.Status != "hold" || applied.DecisionTicketID == "" {
		t.Fatalf("blocked draft not held/ticketed: %+v", applied)
	}
	got, _ := st.GetKnowledge(ctx, k.ID)
	if got.Summary != "evidence summary" || got.Version != 1 {
		t.Fatalf("knowledge changed despite invalid evidence: %+v", got)
	}
	if content, gotTip := wikiNodeContent(t, s, k.NodeID); gotTip != tip || strings.Contains(content, "fake evidence") {
		t.Fatalf("wiki changed despite invalid evidence: tip=%s content=%q", gotTip, content)
	}
}

func TestGenerateWikiPatchEvidenceCrossACLRejected(t *testing.T) {
	ctx := context.Background()
	s, st, acl := testService(t)
	otherACLPolicy, err := st.CreateACL(ctx, "other-evidence-acl", "")
	if err != nil {
		t.Fatal(err)
	}
	otherACL := otherACLPolicy.ID
	writeWikiPage(t, s, "k_cross", "# Page\n\nold page\n")
	k := seedWikiKnowledge(t, s, domain.Knowledge{ID: "k_cross", Title: "Cross ACL page", Summary: "cross summary", ACLPolicyID: acl, Status: "active", Confidence: 0.9}, nil)
	other := seedWikiKnowledge(t, s, domain.Knowledge{ID: "k_other_acl_ev", Title: "Other ACL", Summary: "other summary", ACLPolicyID: otherACL, Status: "active", Confidence: 0.9}, []domain.Evidence{{ID: "ev_other_acl", EvidenceType: "manual", RefPath: "test:other", Quote: "other"}})

	for _, evidenceID := range []string{other.ID, "ev_other_acl"} {
		t.Run(evidenceID, func(t *testing.T) {
			srv, _ := newWikiLLMStub(t, func(call int, payload map[string]any) string {
				return wikiDefaultLLMReply(payload, map[string]any{"evidence_ids": []string{evidenceID}})
			})
			s.LLM = llm.NewClient(llm.Config{APIBase: srv.URL})
			d, err := s.GenerateWikiPatch(ctx, k.ID, domain.WikiPatchUpdate, "admin", "run_cross")
			if err != nil {
				t.Fatal(err)
			}
			if d.Status != "hold" {
				t.Fatalf("cross-ACL evidence draft status = %q, want hold", d.Status)
			}
			for _, id := range decodeWikiIDList(d.EvidenceIDs) {
				if id == evidenceID {
					t.Fatalf("cross-ACL evidence %q persisted in draft", id)
				}
			}
		})
	}
}

func TestGenerateWikiPatchHighRiskAndPolicyGates(t *testing.T) {
	ctx := context.Background()
	t.Run("default high-risk category holds LLM output", func(t *testing.T) {
		s, _, acl := testService(t)
		writeWikiPage(t, s, "k_risk", "# Page\n\nold page\n")
		k := seedWikiKnowledge(t, s, domain.Knowledge{ID: "k_risk", Title: "Risk page", Summary: "risk summary", ACLPolicyID: acl, Status: "active", Confidence: 0.9}, nil)
		srv, _ := newWikiLLMStub(t, wikiReply(map[string]any{"proposed_content": "# Risk page\n\nThis 合同 requires approval before release.\n"}))
		s.LLM = llm.NewClient(llm.Config{APIBase: srv.URL})
		d, err := s.GenerateWikiPatch(ctx, k.ID, domain.WikiPatchUpdate, "admin", "run_risk")
		if err != nil {
			t.Fatal(err)
		}
		if d.Status != "hold" || d.DecisionTicketID == "" {
			t.Fatalf("high-risk draft not held/ticketed: %+v", d)
		}
		if !strings.Contains(d.Reason, "high risk") || !strings.Contains(d.Reason, "合同") {
			t.Fatalf("high-risk reason missing: %q", d.Reason)
		}
	})
	t.Run("low confidence holds", func(t *testing.T) {
		s, _, acl := testService(t)
		writeWikiPage(t, s, "k_lowconf", "# Page\n\nold page\n")
		k := seedWikiKnowledge(t, s, domain.Knowledge{ID: "k_lowconf", Title: "Low confidence", Summary: "low conf summary", ACLPolicyID: acl, Status: "active", Confidence: 0.9}, nil)
		srv, _ := newWikiLLMStub(t, wikiReply(map[string]any{"confidence": 0.2}))
		s.LLM = llm.NewClient(llm.Config{APIBase: srv.URL})
		d, err := s.GenerateWikiPatch(ctx, k.ID, domain.WikiPatchUpdate, "admin", "run_low")
		if err != nil {
			t.Fatal(err)
		}
		if d.Status != "hold" || !strings.Contains(d.Reason, "confidence") {
			t.Fatalf("low-confidence draft not held: status=%q reason=%q", d.Status, d.Reason)
		}
	})
	t.Run("require evidence holds empty evidence", func(t *testing.T) {
		s, _, acl := testService(t)
		writeWikiPage(t, s, "k_noev", "# Page\n\nold page\n")
		k := seedWikiKnowledge(t, s, domain.Knowledge{ID: "k_noev", Title: "No evidence", Summary: "no ev summary", ACLPolicyID: acl, Status: "active", Confidence: 0.9}, nil)
		srv, _ := newWikiLLMStub(t, wikiReply(map[string]any{"evidence_ids": []string{}}))
		s.LLM = llm.NewClient(llm.Config{APIBase: srv.URL})
		d, err := s.GenerateWikiPatch(ctx, k.ID, domain.WikiPatchUpdate, "admin", "run_noev")
		if err != nil {
			t.Fatal(err)
		}
		if d.Status != "hold" || !strings.Contains(d.Reason, "evidence required") {
			t.Fatalf("evidence-required draft not held: status=%q reason=%q", d.Status, d.Reason)
		}
	})
	t.Run("custom keywords and auto_publish false use plan config", func(t *testing.T) {
		s, _, acl := testService(t)
		installWikiTestPlan(t, s, "delivery", func(p *WikiMaintenancePlanConfig) {
			p.RiskPolicy.Keywords = []string{"deadline"}
			p.RiskPolicy.HighRiskCategories = []string{}
		})
		writeWikiPage(t, s, "k_kw", "# Page\n\nold page\n")
		k := seedWikiKnowledge(t, s, domain.Knowledge{ID: "k_kw", Title: "Keyword page", Summary: "keyword summary", ACLPolicyID: acl, Status: "active", Confidence: 0.9}, nil)
		srv, _ := newWikiLLMStub(t, wikiReply(map[string]any{"proposed_content": "# Keyword page\n\nHard deadline for the rollout.\n"}))
		s.LLM = llm.NewClient(llm.Config{APIBase: srv.URL})
		d, err := s.GenerateWikiPatch(ctx, k.ID, domain.WikiPatchUpdate, "admin", "run_kw")
		if err != nil {
			t.Fatal(err)
		}
		if d.Status != "hold" || !strings.Contains(d.Reason, "keyword:deadline") {
			t.Fatalf("custom keyword not enforced: status=%q reason=%q", d.Status, d.Reason)
		}
	})
	t.Run("sensitive content is held", func(t *testing.T) {
		s, _, acl := testService(t)
		writeWikiPage(t, s, "k_secret", "# Page\n\nold page\n")
		k := seedWikiKnowledge(t, s, domain.Knowledge{ID: "k_secret", Title: "Secret page", Summary: "secret summary", ACLPolicyID: acl, Status: "active", Confidence: 0.9}, nil)
		srv, _ := newWikiLLMStub(t, wikiReply(map[string]any{"proposed_content": "# Secret page\n\napi_key=abcd1234efgh5678 should not be published.\n"}))
		s.LLM = llm.NewClient(llm.Config{APIBase: srv.URL})
		d, err := s.GenerateWikiPatch(ctx, k.ID, domain.WikiPatchUpdate, "admin", "run_secret")
		if err != nil {
			t.Fatal(err)
		}
		if d.Status != "hold" || !strings.Contains(d.Reason, "sensitive") {
			t.Fatalf("sensitive content not held: status=%q reason=%q", d.Status, d.Reason)
		}
	})
}

func TestGenerateWikiPatchRetriesInvalidJSONThenSucceeds(t *testing.T) {
	ctx := context.Background()
	s, _, acl := testService(t)
	writeWikiPage(t, s, "k_retry", "# Page\n\nold page\n")
	k := seedWikiKnowledge(t, s, domain.Knowledge{ID: "k_retry", Title: "Retry page", Summary: "retry summary", ACLPolicyID: acl, Status: "active", Confidence: 0.9}, nil)
	srv, stub := newWikiLLMStub(t, func(call int, payload map[string]any) string {
		if call == 1 {
			return "not json at all"
		}
		return wikiDefaultLLMReply(payload, nil)
	})
	s.LLM = llm.NewClient(llm.Config{APIBase: srv.URL})
	d, err := s.GenerateWikiPatch(ctx, k.ID, domain.WikiPatchUpdate, "admin", "run_retry")
	if err != nil {
		t.Fatal(err)
	}
	if stub.calls != 2 {
		t.Fatalf("llm calls = %d, want 2", stub.calls)
	}
	if d.Status != "draft" || !strings.Contains(d.Content, "LLM Update content") {
		t.Fatalf("retry did not recover LLM output: status=%q content=%q reason=%q", d.Status, d.Content, d.Reason)
	}
}

func TestGenerateWikiDraftLegacySummaryPipelineStillWorks(t *testing.T) {
	ctx := context.Background()
	s, _, acl := testService(t)
	k := seedWikiKnowledge(t, s, domain.Knowledge{ID: "k_legacy_refine", Title: "Legacy page", Summary: "old summary", ACLPolicyID: acl, Status: "active", Confidence: 0.9}, nil)
	writeWikiPage(t, s, k.NodeID, "# Legacy page\n\nold summary\n")
	srv, _ := newWikiLLMStub(t, func(call int, payload map[string]any) string {
		return `{"summary":"refined legacy summary"}`
	})
	s.LLM = llm.NewClient(llm.Config{APIBase: srv.URL})
	d, err := s.GenerateWikiDraft(ctx, k.ID, "admin")
	if err != nil {
		t.Fatal(err)
	}
	if d.PatchType != domain.WikiPatchUpdate || !strings.Contains(d.Content, "refined legacy summary") {
		t.Fatalf("legacy draft = %+v", d)
	}
	applied, err := s.ApplyWikiDraft(ctx, d.ID, "admin")
	if err != nil || applied.Status != "published" {
		t.Fatalf("legacy apply = %+v err=%v", applied, err)
	}
	got, _ := s.St.GetKnowledge(ctx, k.ID)
	if got.Summary != "refined legacy summary" {
		t.Fatalf("legacy apply summary = %q", got.Summary)
	}
}

func TestGenerateWikiPatchAutoClassification(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		name  string
		setup func(t *testing.T, s *Service, st *store.Store, acl string) domain.Knowledge
		want  string
	}{
		{
			name: "missing wiki node -> Create",
			setup: func(t *testing.T, s *Service, st *store.Store, acl string) domain.Knowledge {
				return seedWikiKnowledge(t, s, domain.Knowledge{ID: "k_auto_create", Title: "Create page", Summary: "create summary", ACLPolicyID: acl, Status: "active", Confidence: 0.9}, nil)
			},
			want: domain.WikiPatchCreate,
		},
		{
			name: "expired -> Expire",
			setup: func(t *testing.T, s *Service, st *store.Store, acl string) domain.Knowledge {
				past := "2025-01-01T00:00:00Z"
				k := seedWikiKnowledge(t, s, domain.Knowledge{ID: "k_auto_expire", Title: "Expire page", Summary: "expire summary", ACLPolicyID: acl, Status: "active", Confidence: 0.9, ValidTo: &past}, nil)
				writeWikiPage(t, s, k.NodeID, "# Expire page\n\nold\n")
				return k
			},
			want: domain.WikiPatchExpire,
		},
		{
			name: "open conflict -> Conflict",
			setup: func(t *testing.T, s *Service, st *store.Store, acl string) domain.Knowledge {
				k := seedWikiKnowledge(t, s, domain.Knowledge{ID: "k_auto_conflict", Title: "Conflict page", Summary: "conflict summary", ACLPolicyID: acl, Status: "active", Confidence: 0.9}, nil)
				peer := seedWikiKnowledge(t, s, domain.Knowledge{ID: "k_auto_conflict_peer", Title: "Peer", Summary: "peer summary", ACLPolicyID: acl, Status: "active", Confidence: 0.9}, nil)
				writeWikiPage(t, s, k.NodeID, "# Conflict page\n\nold\n")
				if err := st.InsertKnowledgeConflict(ctx, domain.KnowledgeConflict{ID: "kc_auto", KnowledgeID: k.ID, OtherKnowledgeID: peer.ID, ConflictType: "contradiction", Status: "open", Reason: "x", CreatedAt: domain.Now()}); err != nil {
					t.Fatal(err)
				}
				return k
			},
			want: domain.WikiPatchConflict,
		},
		{
			name: "merged lineage -> Merge",
			setup: func(t *testing.T, s *Service, st *store.Store, acl string) domain.Knowledge {
				k := seedWikiKnowledge(t, s, domain.Knowledge{ID: "k_auto_merged", Title: "Merged page", Summary: "merged summary", ACLPolicyID: acl, Status: "merged", Confidence: 0.9}, nil)
				writeWikiPage(t, s, k.NodeID, "# Merged page\n\nold\n")
				return k
			},
			want: domain.WikiPatchMerge,
		},
		{
			name: "duplicate page -> Merge",
			setup: func(t *testing.T, s *Service, st *store.Store, acl string) domain.Knowledge {
				old := seedWikiKnowledge(t, s, domain.Knowledge{ID: "k_auto_dup_old", Title: "Shared title", Summary: "unique old body", ACLPolicyID: acl, Status: "active", Confidence: 0.9, CreatedAt: "2026-01-01T00:00:00Z", UpdatedAt: "2026-01-01T00:00:00Z"}, nil)
				_ = old
				k := seedWikiKnowledge(t, s, domain.Knowledge{ID: "k_auto_dup_new", Title: "Shared title", Summary: "unique new body", ACLPolicyID: acl, Status: "active", Confidence: 0.9}, nil)
				writeWikiPage(t, s, k.NodeID, "# Shared title\n\nold\n")
				return k
			},
			want: domain.WikiPatchMerge,
		},
		{
			name: "rejected feedback -> Correct",
			setup: func(t *testing.T, s *Service, st *store.Store, acl string) domain.Knowledge {
				k := seedWikiKnowledge(t, s, domain.Knowledge{ID: "k_auto_correct", Title: "Correct page", Summary: "correct summary", ACLPolicyID: acl, Status: "active", Confidence: 0.9}, nil)
				writeWikiPage(t, s, k.NodeID, "# Correct page\n\nold\n")
				if err := st.ReplaceSearchFeedback(ctx, "srch_auto", []domain.SearchFeedback{{ID: "sf_auto", KnowledgeID: k.ID, Verdict: "rejected", TaskOutcome: "failed", Note: "wrong", Actor: "agent", CreatedAt: domain.Now(), UpdatedAt: domain.Now()}}); err != nil {
					t.Fatal(err)
				}
				return k
			},
			want: domain.WikiPatchCorrect,
		},
		{
			name: "explicit links -> Link",
			setup: func(t *testing.T, s *Service, st *store.Store, acl string) domain.Knowledge {
				k := seedWikiKnowledge(t, s, domain.Knowledge{ID: "k_auto_link", Title: "Link page", Summary: "link summary", ACLPolicyID: acl, Status: "active", Confidence: 0.9}, nil)
				peer := seedWikiKnowledge(t, s, domain.Knowledge{ID: "k_auto_link_peer", Title: "Peer", Summary: "peer summary", ACLPolicyID: acl, Status: "active", Confidence: 0.9}, nil)
				writeWikiPage(t, s, k.NodeID, "# Link page\n\nold\n")
				if err := st.UpsertActivationEdge(ctx, domain.ActivationEdge{SrcID: k.ID, DstID: peer.ID, EdgeType: "explicit_link", Weight: 0.8, Source: "manual", UpdatedAt: domain.Now()}); err != nil {
					t.Fatal(err)
				}
				return k
			},
			want: domain.WikiPatchLink,
		},
		{
			name: "otherwise -> Update",
			setup: func(t *testing.T, s *Service, st *store.Store, acl string) domain.Knowledge {
				k := seedWikiKnowledge(t, s, domain.Knowledge{ID: "k_auto_update", Title: "Update page", Summary: "update summary", ACLPolicyID: acl, Status: "active", Confidence: 0.9}, nil)
				writeWikiPage(t, s, k.NodeID, "# Update page\n\nold\n")
				return k
			},
			want: domain.WikiPatchUpdate,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s, st, acl := testService(t)
			k := tc.setup(t, s, st, acl)
			got, err := s.ClassifyWikiPatchType(ctx, k)
			if err != nil {
				t.Fatal(err)
			}
			if got != tc.want {
				t.Fatalf("ClassifyWikiPatchType = %q, want %q", got, tc.want)
			}
			// Empty patch_type on generation uses the same classification.
			d, err := s.GenerateWikiPatch(ctx, k.ID, "", "admin", "run_auto")
			if err != nil {
				t.Fatal(err)
			}
			if d.PatchType != tc.want {
				t.Fatalf("auto-generated patch_type = %q, want %q", d.PatchType, tc.want)
			}
		})
	}
}

func TestApplyWikiPatchTypesWriteBackIndexAndAudit(t *testing.T) {
	ctx := context.Background()

	t.Run("Create", func(t *testing.T) {
		s, st, acl := testService(t)
		fake := &wikiSearchRecorder{}
		s.Search = fake
		k := seedWikiKnowledge(t, s, domain.Knowledge{ID: "k_create", Title: "Created page", Summary: "created summary", ACLPolicyID: acl, Status: "active", Confidence: 0.9}, []domain.Evidence{{ID: "ev_create", EvidenceType: "manual", RefPath: "test:create", Quote: "evidence"}})
		d, err := s.GenerateWikiPatch(ctx, k.ID, domain.WikiPatchCreate, "admin", "run_create")
		if err != nil {
			t.Fatal(err)
		}
		if d.Status != "hold" {
			t.Fatalf("deterministic Create should be held, got %q", d.Status)
		}
		applied, err := s.ApplyWikiDraft(ctx, d.ID, "admin")
		if err != nil {
			t.Fatalf("apply Create: %v", err)
		}
		if applied.Status != "published" || applied.PublishedCommit == "" || applied.PublishedVersion != 2 {
			t.Fatalf("published Create draft = %+v", applied)
		}
		got, _ := st.GetKnowledge(ctx, k.ID)
		if got.Summary != "created summary" || got.Version != 2 || got.Status != "active" {
			t.Fatalf("knowledge after Create apply = %+v", got)
		}
		content, tip := wikiNodeContent(t, s, k.NodeID)
		if tip != applied.PublishedCommit || !strings.Contains(content, "# Created page") || !strings.Contains(content, "created summary") {
			t.Fatalf("wiki after Create apply: tip=%s content=%q", tip, content)
		}
		meta := wikiCommitMeta(t, s, k.NodeID, tip)
		if meta["patch_id"] != d.ID || meta["patch_type"] != domain.WikiPatchCreate || meta["run_id"] != "run_create" || meta["evidence_ids"] == "" {
			t.Fatalf("wiki meta missing patch fields: %+v", meta)
		}
		indexed, _ := fake.snapshot()
		if len(indexed) != 1 || indexed[0].KnowledgeID != k.ID || indexed[0].Text != "created summary" {
			t.Fatalf("Create index payload = %+v", indexed)
		}
		chunks, _ := st.GetKnowledgeChunks(ctx, k.ID)
		if len(chunks) != 1 || chunks[0].Content != "created summary" || len(chunks[0].Embedding) == 0 {
			t.Fatalf("Create chunk 0 not rewritten: %+v", chunks)
		}
		if !wikiAuditExists(t, st, "wiki_publish", k.ID) || !wikiAuditExists(t, st, "wiki_patch_created", d.ID) {
			t.Fatal("missing audit entries for Create apply")
		}
	})

	t.Run("Update via LLM changes knowledge summary", func(t *testing.T) {
		s, st, acl := testService(t)
		fake := &wikiSearchRecorder{}
		s.Search = fake
		k := seedWikiKnowledge(t, s, domain.Knowledge{ID: "k_update", Title: "Update page", Summary: "old knowledge summary", ACLPolicyID: acl, Status: "active", Confidence: 0.9}, []domain.Evidence{{ID: "ev_update", EvidenceType: "manual", RefPath: "test:update", Quote: "evidence"}})
		writeWikiPage(t, s, k.NodeID, "# Update page\n\nold wiki body\n")
		srv, _ := newWikiLLMStub(t, wikiReply(nil))
		s.LLM = llm.NewClient(llm.Config{APIBase: srv.URL})
		d, err := s.GenerateWikiPatch(ctx, k.ID, domain.WikiPatchUpdate, "admin", "run_update")
		if err != nil {
			t.Fatal(err)
		}
		if d.Status != "draft" {
			t.Fatalf("LLM Update draft status = %q reason=%q", d.Status, d.Reason)
		}
		if _, err := s.ApplyWikiDraft(ctx, d.ID, "admin"); err != nil {
			t.Fatalf("apply Update: %v", err)
		}
		got, _ := st.GetKnowledge(ctx, k.ID)
		wantSummary := "LLM Update content for k_update."
		if got.Summary != wantSummary || got.Version != 2 {
			t.Fatalf("knowledge after Update apply = %+v", got)
		}
		content, tip := wikiNodeContent(t, s, k.NodeID)
		if !strings.Contains(content, wantSummary) {
			t.Fatalf("wiki content after Update apply = %q", content)
		}
		meta := wikiCommitMeta(t, s, k.NodeID, tip)
		if meta["patch_id"] != d.ID || meta["patch_type"] != domain.WikiPatchUpdate || meta["version"] != "2" {
			t.Fatalf("Update wiki meta = %+v", meta)
		}
		indexed, _ := fake.snapshot()
		if len(indexed) != 1 || indexed[0].Text != wantSummary {
			t.Fatalf("Update index payload = %+v", indexed)
		}
		chunks, _ := st.GetKnowledgeChunks(ctx, k.ID)
		if chunks[0].Content != wantSummary || chunks[0].ContentHash != sha256Hex([]byte(wantSummary)) {
			t.Fatalf("Update chunk 0 = %+v", chunks[0])
		}
	})

	t.Run("Link writes related-links section", func(t *testing.T) {
		s, st, acl := testService(t)
		fake := &wikiSearchRecorder{}
		s.Search = fake
		k := seedWikiKnowledge(t, s, domain.Knowledge{ID: "k_link", Title: "Link page", Summary: "link page summary", ACLPolicyID: acl, Status: "active", Confidence: 0.9}, nil)
		peer := seedWikiKnowledge(t, s, domain.Knowledge{ID: "k_link_peer", Title: "Peer page", Summary: "peer summary", ACLPolicyID: acl, Status: "active", Confidence: 0.9}, nil)
		writeWikiPage(t, s, k.NodeID, "# Link page\n\nold link body\n")
		if err := st.UpsertActivationEdge(ctx, domain.ActivationEdge{SrcID: k.ID, DstID: peer.ID, EdgeType: "explicit_link", Weight: 0.8, Source: "manual", UpdatedAt: domain.Now()}); err != nil {
			t.Fatal(err)
		}
		d, err := s.GenerateWikiPatch(ctx, k.ID, domain.WikiPatchLink, "admin", "run_link")
		if err != nil {
			t.Fatal(err)
		}
		applied, err := s.ApplyWikiDraft(ctx, d.ID, "admin")
		if err != nil {
			t.Fatalf("apply Link: %v", err)
		}
		got, _ := st.GetKnowledge(ctx, k.ID)
		if !strings.Contains(got.Summary, "## Related links") || !strings.Contains(got.Summary, "[Peer page](wiki:k_link_peer)") {
			t.Fatalf("Link apply summary = %q", got.Summary)
		}
		if got.Version != 2 || applied.Status != "published" {
			t.Fatalf("Link apply state = knowledge version %d, draft %+v", got.Version, applied)
		}
		content, _ := wikiNodeContent(t, s, k.NodeID)
		if !strings.Contains(content, "wiki:k_link_peer") {
			t.Fatalf("Link wiki content missing related link: %q", content)
		}
		indexed, _ := fake.snapshot()
		if len(indexed) == 0 || !strings.Contains(indexed[0].Text, "wiki:k_link_peer") {
			t.Fatalf("Link index payload = %+v", indexed)
		}
	})

	t.Run("Correct includes evidence and feedback", func(t *testing.T) {
		s, st, acl := testService(t)
		fake := &wikiSearchRecorder{}
		s.Search = fake
		k := seedWikiKnowledge(t, s, domain.Knowledge{ID: "k_correct", Title: "Correct page", Summary: "seed correct summary", ACLPolicyID: acl, Status: "active", Confidence: 0.9}, []domain.Evidence{{ID: "ev_correct", EvidenceType: "manual", RefPath: "test:correct", Quote: "correct quote"}})
		writeWikiPage(t, s, k.NodeID, "# Correct page\n\nold correct body\n")
		if err := st.ReplaceSearchFeedback(ctx, "srch_correct", []domain.SearchFeedback{{ID: "sf_correct", KnowledgeID: k.ID, Verdict: "rejected", TaskOutcome: "failed", Note: "needs correction", Actor: "agent", CreatedAt: domain.Now(), UpdatedAt: domain.Now()}}); err != nil {
			t.Fatal(err)
		}
		d, err := s.GenerateWikiPatch(ctx, k.ID, domain.WikiPatchCorrect, "admin", "run_correct")
		if err != nil {
			t.Fatal(err)
		}
		applied, err := s.ApplyWikiDraft(ctx, d.ID, "admin")
		if err != nil {
			t.Fatalf("apply Correct: %v", err)
		}
		got, _ := st.GetKnowledge(ctx, k.ID)
		if !strings.Contains(got.Summary, "## Evidence") || !strings.Contains(got.Summary, "ev_correct") || !strings.Contains(got.Summary, "Open corrections") {
			t.Fatalf("Correct apply summary = %q", got.Summary)
		}
		if got.Version != 2 || applied.Status != "published" {
			t.Fatalf("Correct apply state = version %d draft %q", got.Version, applied.Status)
		}
		indexed, _ := fake.snapshot()
		if len(indexed) == 0 || !strings.Contains(indexed[0].Text, "ev_correct") {
			t.Fatalf("Correct index payload = %+v", indexed)
		}
	})

	t.Run("Conflict hold draft applies manually and resolves conflict", func(t *testing.T) {
		s, st, acl := testService(t)
		fake := &wikiSearchRecorder{}
		s.Search = fake
		k := seedWikiKnowledge(t, s, domain.Knowledge{ID: "k_conflict", Title: "Conflict page", Summary: "conflict summary", ACLPolicyID: acl, Status: "active", Confidence: 0.9}, nil)
		peer := seedWikiKnowledge(t, s, domain.Knowledge{ID: "k_conflict_peer", Title: "Peer", Summary: "peer summary", ACLPolicyID: acl, Status: "active", Confidence: 0.9}, nil)
		writeWikiPage(t, s, k.NodeID, "# Conflict page\n\nold conflict body\n")
		conflict := domain.KnowledgeConflict{ID: "kc_apply", KnowledgeID: k.ID, OtherKnowledgeID: peer.ID, ProjectID: "proj", KnowledgeDomain: "delivery", ConflictType: "contradiction", DetectedBy: "rule", Status: "open", Reason: "disagree", CreatedAt: domain.Now()}
		if err := st.InsertKnowledgeConflict(ctx, conflict); err != nil {
			t.Fatal(err)
		}
		d, err := s.GenerateWikiPatch(ctx, k.ID, domain.WikiPatchConflict, "admin", "run_conflict")
		if err != nil {
			t.Fatal(err)
		}
		if d.Status != "hold" || d.DecisionTicketID == "" || d.Target != peer.NodeID {
			t.Fatalf("deterministic Conflict draft = %+v", d)
		}
		applied, err := s.ApplyWikiDraft(ctx, d.ID, "admin")
		if err != nil {
			t.Fatalf("manual Conflict apply: %v", err)
		}
		if applied.Status != "published" || applied.PublishedVersion != 2 {
			t.Fatalf("Conflict apply draft = %+v", applied)
		}
		got, _ := st.GetKnowledge(ctx, k.ID)
		if !strings.Contains(got.Summary, "Conflict") || !strings.Contains(got.Summary, "待补充") || got.Version != 2 {
			t.Fatalf("Conflict apply summary = %q version=%d", got.Summary, got.Version)
		}
		updated, err := st.GetKnowledgeConflict(ctx, conflict.ID)
		if err != nil {
			t.Fatal(err)
		}
		if updated.Status != "resolved" || updated.Resolution != "wiki_patch" || updated.ResolvedBy != "admin" {
			t.Fatalf("conflict not resolved by patch apply: %+v", updated)
		}
		ticket, _ := st.GetDecisionTicket(ctx, d.DecisionTicketID)
		if ticket.Status != "approved" {
			t.Fatalf("conflict maintenance ticket status = %q, want approved", ticket.Status)
		}
		indexed, _ := fake.snapshot()
		if len(indexed) == 0 || !strings.Contains(indexed[0].Text, "Conflict") {
			t.Fatalf("Conflict index payload = %+v", indexed)
		}
	})

	t.Run("Expire sets expired deindexes and writes wiki", func(t *testing.T) {
		s, st, acl := testService(t)
		fake := &wikiSearchRecorder{}
		s.Search = fake
		past := "2025-01-01T00:00:00Z"
		k := seedWikiKnowledge(t, s, domain.Knowledge{ID: "k_expire", Title: "Expire page", Summary: "expire summary", ACLPolicyID: acl, Status: "active", Confidence: 0.9, ValidTo: &past}, nil)
		writeWikiPage(t, s, k.NodeID, "# Expire page\n\nold expire body\n")
		d, err := s.GenerateWikiPatch(ctx, k.ID, domain.WikiPatchExpire, "admin", "run_expire")
		if err != nil {
			t.Fatal(err)
		}
		if d.Status != "hold" {
			t.Fatalf("deterministic Expire should be held, got %q", d.Status)
		}
		applied, err := s.ApplyWikiDraft(ctx, d.ID, "admin")
		if err != nil {
			t.Fatalf("apply Expire: %v", err)
		}
		got, _ := st.GetKnowledge(ctx, k.ID)
		if got.Status != "expired" || got.Version != 2 || !strings.Contains(got.Summary, "已过期") {
			t.Fatalf("knowledge after Expire = %+v", got)
		}
		indexed, deleted := fake.snapshot()
		if len(indexed) != 0 {
			t.Fatalf("Expire must not index content: %+v", indexed)
		}
		if !hasString(deleted, k.ID) {
			t.Fatalf("Expire did not deindex knowledge: %v", deleted)
		}
		content, tip := wikiNodeContent(t, s, k.NodeID)
		if !strings.Contains(content, "已过期") || tip != applied.PublishedCommit {
			t.Fatalf("Expire wiki commit = tip %s content %q", tip, content)
		}
		meta := wikiCommitMeta(t, s, k.NodeID, tip)
		if meta["status"] != "expired" || meta["patch_type"] != domain.WikiPatchExpire {
			t.Fatalf("Expire wiki meta = %+v", meta)
		}
		if applied.Status != "published" {
			t.Fatalf("Expire draft status = %q", applied.Status)
		}
	})

	t.Run("Merge combines pages supersedes redirects and deindexes", func(t *testing.T) {
		s, st, acl := testService(t)
		fake := &wikiSearchRecorder{}
		s.Search = fake
		old := seedWikiKnowledge(t, s, domain.Knowledge{ID: "k_merge_old", Title: "Merge page", Summary: "merge old body", ACLPolicyID: acl, Status: "active", Confidence: 0.9, CreatedAt: "2026-01-01T00:00:00Z", UpdatedAt: "2026-01-01T00:00:00Z"}, nil)
		newer := seedWikiKnowledge(t, s, domain.Knowledge{ID: "k_merge_new", Title: "Merge page", Summary: "merge new body", ACLPolicyID: acl, Status: "active", Confidence: 0.9}, nil)
		oldTip := writeWikiPage(t, s, old.NodeID, "# Merge page\n\nmerge old body\n")
		newTip := writeWikiPage(t, s, newer.NodeID, "# Merge page\n\nmerge new body\n")
		d, err := s.GenerateWikiPatch(ctx, newer.ID, domain.WikiPatchMerge, "admin", "run_merge")
		if err != nil {
			t.Fatal(err)
		}
		if d.Status != "hold" || d.Target != old.NodeID || d.BaseCommit != oldTip {
			t.Fatalf("Merge draft = status %q target %q base %q", d.Status, d.Target, d.BaseCommit)
		}
		if got := decodeWikiIDList(d.MergeTargets); !reflect.DeepEqual(got, []string{newer.NodeID}) {
			t.Fatalf("merge targets = %v", got)
		}
		applied, err := s.ApplyWikiDraft(ctx, d.ID, "admin")
		if err != nil {
			t.Fatalf("apply Merge: %v", err)
		}
		if applied.Status != "published" || applied.PublishedVersion != 2 {
			t.Fatalf("Merge apply draft = %+v", applied)
		}
		gotOld, _ := st.GetKnowledge(ctx, old.ID)
		if !strings.Contains(gotOld.Summary, "merge old body") || !strings.Contains(gotOld.Summary, "merge new body") || gotOld.Version != 2 {
			t.Fatalf("merged primary = %+v", gotOld)
		}
		gotNew, _ := st.GetKnowledge(ctx, newer.ID)
		if gotNew.Status != "superseded" || gotNew.Version != 2 {
			t.Fatalf("merged-away knowledge = %+v", gotNew)
		}
		// Primary wiki gets combined content; merged-away node gets redirect commit.
		primaryContent, primaryTip := wikiNodeContent(t, s, old.NodeID)
		if !strings.Contains(primaryContent, "## Merged from") || !strings.Contains(primaryContent, "merge new body") {
			t.Fatalf("primary wiki after merge = %q", primaryContent)
		}
		primaryMeta := wikiCommitMeta(t, s, old.NodeID, primaryTip)
		if primaryMeta["patch_type"] != domain.WikiPatchMerge || primaryMeta["merge_targets"] == "" {
			t.Fatalf("primary merge meta = %+v", primaryMeta)
		}
		redirectContent, redirectTip := wikiNodeContent(t, s, newer.NodeID)
		if redirectTip == newTip {
			t.Fatalf("merge target wiki tip unchanged")
		}
		if !strings.Contains(redirectContent, "已合并") || !strings.Contains(redirectContent, old.NodeID) {
			t.Fatalf("redirect wiki content = %q", redirectContent)
		}
		redirectMeta := wikiCommitMeta(t, s, newer.NodeID, redirectTip)
		if redirectMeta["status"] != "superseded" || redirectMeta["redirect_to"] != old.NodeID || redirectMeta["merged_into"] != old.NodeID {
			t.Fatalf("redirect meta = %+v", redirectMeta)
		}
		indexed, deleted := fake.snapshot()
		if !hasString(deleted, newer.ID) || !hasString(deleted, old.ID) {
			// old.ID may be deleted only when it was previously indexed; only
			// the merged-away item is guaranteed to be deindexed.
			if !hasString(deleted, newer.ID) {
				t.Fatalf("merged-away knowledge not deindexed: %v", deleted)
			}
		}
		foundOldIndex := false
		for _, c := range indexed {
			if c.KnowledgeID == old.ID && strings.Contains(c.Text, "merge new body") {
				foundOldIndex = true
			}
			if c.KnowledgeID == newer.ID {
				t.Fatalf("merged-away knowledge was indexed: %+v", c)
			}
		}
		if !foundOldIndex {
			t.Fatalf("merged primary not indexed with combined body: %+v", indexed)
		}
		if !wikiAuditExists(t, st, "wiki_merge_target_superseded", newer.ID) {
			t.Fatal("missing merge target superseded audit")
		}
	})
}

func TestApplyWikiDraftStaleOptimisticLock(t *testing.T) {
	ctx := context.Background()
	s, st, acl := testService(t)
	fake := &wikiSearchRecorder{}
	s.Search = fake
	k := seedWikiKnowledge(t, s, domain.Knowledge{ID: "k_stale", Title: "Stale page", Summary: "stale knowledge summary", ACLPolicyID: acl, Status: "active", Confidence: 0.9}, nil)
	writeWikiPage(t, s, k.NodeID, "# Stale page\n\nold wiki body\n")
	d, err := s.GenerateWikiPatch(ctx, k.ID, domain.WikiPatchUpdate, "admin", "run_stale")
	if err != nil {
		t.Fatal(err)
	}
	if d.BaseCommit == "" {
		t.Fatal("draft base commit is empty")
	}
	// Another run/person advances the formal tip after the draft was created.
	newTip := writeWikiPage(t, s, k.NodeID, "# Stale page\n\nconcurrent wiki edit\n")
	fake.reset()
	applied, err := s.ApplyWikiDraft(ctx, d.ID, "admin")
	if !errors.Is(err, ErrWikiDraftStale) {
		t.Fatalf("stale apply error = %v, want ErrWikiDraftStale", err)
	}
	if applied.Status != "stale" {
		t.Fatalf("stale draft status = %q, want stale", applied.Status)
	}
	got, _ := st.GetKnowledge(ctx, k.ID)
	if got.Summary != "stale knowledge summary" || got.Version != 1 {
		t.Fatalf("stale apply changed knowledge: %+v", got)
	}
	content, tip := wikiNodeContent(t, s, k.NodeID)
	if tip != newTip || !strings.Contains(content, "concurrent wiki edit") {
		t.Fatalf("stale apply overwrote latest wiki tip: %s content=%q", tip, content)
	}
	indexed, deleted := fake.snapshot()
	if len(indexed) != 0 || len(deleted) != 0 {
		t.Fatalf("stale apply touched the index: indexed=%v deleted=%v", indexed, deleted)
	}
	if !wikiAuditExists(t, st, "wiki_patch_stale", d.ID) {
		t.Fatal("missing wiki_patch_stale audit")
	}
}

func TestApplyWikiDraftCompensatesOnIndexFailure(t *testing.T) {
	ctx := context.Background()

	t.Run("update index failure restores knowledge chunk version and wiki", func(t *testing.T) {
		s, st, acl := testService(t)
		fake := &wikiSearchRecorder{}
		s.Search = fake
		k := seedWikiKnowledge(t, s, domain.Knowledge{ID: "k_idx_fail", Title: "Index fail page", Summary: "original summary", ACLPolicyID: acl, Status: "active", Confidence: 0.9}, []domain.Evidence{{ID: "ev_idx_fail", EvidenceType: "manual", RefPath: "test:idx", Quote: "q"}})
		writeWikiPage(t, s, k.NodeID, "# Index fail page\n\nold wiki body\n")
		d, err := s.GenerateWikiPatch(ctx, k.ID, domain.WikiPatchUpdate, "admin", "run_idx")
		if err != nil {
			t.Fatal(err)
		}
		fake.failIndex = true
		applied, err := s.ApplyWikiDraft(ctx, d.ID, "admin")
		if err == nil {
			t.Fatal("apply succeeded despite index failure")
		}
		if applied.Status != "hold" {
			t.Fatalf("failed apply changed draft status to %q", applied.Status)
		}
		got, _ := st.GetKnowledge(ctx, k.ID)
		if got.Summary != "original summary" || got.Version != 1 {
			t.Fatalf("knowledge not compensated: %+v", got)
		}
		chunks, _ := st.GetKnowledgeChunks(ctx, k.ID)
		if len(chunks) != 1 || chunks[0].Content != "original summary" {
			t.Fatalf("chunk not compensated: %+v", chunks)
		}
		versions, _ := st.ListKnowledgeVersions(ctx, k.ID)
		if len(versions) != 1 {
			t.Fatalf("knowledge_version not trimmed after compensation: %+v", versions)
		}
		content, tip := wikiNodeContent(t, s, k.NodeID)
		if tip != d.BaseCommit || !strings.Contains(content, "old wiki body") {
			t.Fatalf("wiki changed on index failure: tip=%s content=%q", tip, content)
		}
		if !wikiAuditExists(t, st, "wiki_index_error", d.ID) {
			t.Fatal("missing wiki_index_error audit")
		}
		indexed, _ := fake.snapshot()
		if len(indexed) != 0 {
			t.Fatalf("failed index recorded as success: %+v", indexed)
		}
	})

	t.Run("expire deindex failure restores active state", func(t *testing.T) {
		s, st, acl := testService(t)
		fake := &wikiSearchRecorder{failDelete: true}
		s.Search = fake
		past := "2025-01-01T00:00:00Z"
		k := seedWikiKnowledge(t, s, domain.Knowledge{ID: "k_del_fail", Title: "Delete fail page", Summary: "original expirable summary", ACLPolicyID: acl, Status: "active", Confidence: 0.9, ValidTo: &past}, nil)
		writeWikiPage(t, s, k.NodeID, "# Delete fail page\n\nold wiki body\n")
		d, err := s.GenerateWikiPatch(ctx, k.ID, domain.WikiPatchExpire, "admin", "run_del")
		if err != nil {
			t.Fatal(err)
		}
		applied, err := s.ApplyWikiDraft(ctx, d.ID, "admin")
		if err == nil {
			t.Fatal("expire succeeded despite index delete failure")
		}
		if applied.Status != "hold" {
			t.Fatalf("failed expire draft status = %q", applied.Status)
		}
		got, _ := st.GetKnowledge(ctx, k.ID)
		if got.Status != "active" || got.Summary != "original expirable summary" || got.Version != 1 {
			t.Fatalf("knowledge not compensated after delete failure: %+v", got)
		}
		content, tip := wikiNodeContent(t, s, k.NodeID)
		if tip != d.BaseCommit || !strings.Contains(content, "old wiki body") {
			t.Fatalf("wiki changed on expire failure: tip=%s content=%q", tip, content)
		}
		if !wikiAuditExists(t, st, "wiki_index_error", d.ID) {
			t.Fatal("missing wiki_index_error audit for deindex failure")
		}
	})
}

func TestApplyWikiDraftCompensatesOnWikiFailure(t *testing.T) {
	ctx := context.Background()
	s, st, acl := testService(t)
	fake := &wikiSearchRecorder{}
	s.Search = fake
	k := seedWikiKnowledge(t, s, domain.Knowledge{ID: "k_wiki_fail", Title: "Wiki fail page", Summary: "wiki fail original summary", ACLPolicyID: acl, Status: "active", Confidence: 0.9}, []domain.Evidence{{ID: "ev_wiki_fail", EvidenceType: "manual", RefPath: "test:wf", Quote: "q"}})
	baseTip := writeWikiPage(t, s, k.NodeID, "# Wiki fail page\n\nold wiki-fail body\n")
	d, err := s.GenerateWikiPatch(ctx, k.ID, domain.WikiPatchUpdate, "admin", "run_wiki_fail")
	if err != nil {
		t.Fatal(err)
	}
	// Install a failing git reference-transaction hook so the wiki ref update
	// fails after the knowledge/version/chunk transaction and index update
	// succeeded (git commit-tree itself still runs, update-ref fails).
	hookDir := filepath.Join(s.Cfg.DataDir, "wiki", "hooks")
	if err := os.MkdirAll(hookDir, 0o755); err != nil {
		t.Fatal(err)
	}
	hookPath := filepath.Join(hookDir, "reference-transaction")
	if err := os.WriteFile(hookPath, []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Remove(hookPath) }()
	applied, err := s.ApplyWikiDraft(ctx, d.ID, "admin")
	if err == nil {
		t.Skip("git reference-transaction hook was not honoured by this git build")
	}
	if applied.Status != "hold" {
		t.Fatalf("failed wiki apply draft status = %q, want hold", applied.Status)
	}
	got, _ := st.GetKnowledge(ctx, k.ID)
	if got.Summary != "wiki fail original summary" || got.Version != 1 {
		t.Fatalf("knowledge not compensated after wiki failure: %+v", got)
	}
	chunks, _ := st.GetKnowledgeChunks(ctx, k.ID)
	if chunks[0].Content != "wiki fail original summary" {
		t.Fatalf("chunk not compensated after wiki failure: %+v", chunks[0])
	}
	versions, _ := st.ListKnowledgeVersions(ctx, k.ID)
	if len(versions) != 1 {
		t.Fatalf("knowledge_version not trimmed after wiki failure: %+v", versions)
	}
	content, tip := wikiNodeContent(t, s, k.NodeID)
	if tip != baseTip || !strings.Contains(content, "old wiki-fail body") {
		t.Fatalf("wiki changed after failed wiki commit: tip=%s content=%q", tip, content)
	}
	// The knowledge was restored to its previous state and the old chunk was
	// re-indexed to undo the index update that preceded the wiki failure.
	indexed, _ := fake.snapshot()
	restoredIndex := false
	for _, c := range indexed {
		if c.KnowledgeID == k.ID && c.Text == "wiki fail original summary" {
			restoredIndex = true
		}
	}
	if !restoredIndex {
		t.Fatalf("wiki-failure compensation did not restore the index: %+v", indexed)
	}
	if !wikiAuditExists(t, st, "wiki_publish_error", d.ID) {
		t.Fatal("missing wiki_publish_error audit")
	}
}

func TestRollbackWikiPatchRestoresWikiAndKnowledge(t *testing.T) {
	ctx := context.Background()

	t.Run("update patch rollback", func(t *testing.T) {
		s, st, acl := testService(t)
		fake := &wikiSearchRecorder{}
		s.Search = fake
		k := seedWikiKnowledge(t, s, domain.Knowledge{ID: "k_rb", Title: "Rollback page", Summary: "before patch summary", ACLPolicyID: acl, Status: "active", Confidence: 0.9}, []domain.Evidence{{ID: "ev_rb", EvidenceType: "manual", RefPath: "test:rb", Quote: "q"}})
		base := writeWikiPage(t, s, k.NodeID, "# Rollback page\n\nwiki v1 body\n")
		now := domain.Now()
		d := domain.WikiDraft{
			ID: "wd_rb", KnowledgeID: k.ID, NodeID: k.NodeID,
			Content: "# Rollback page\n\npatched summary\n", BaseCommit: base,
			Status: "draft", PatchType: domain.WikiPatchUpdate,
			EvidenceIDs: encodeWikiIDList([]string{k.ID, "ev_rb"}), Confidence: 0.9,
			CreatedAt: now, UpdatedAt: now,
		}
		if err := st.InsertWikiDraft(ctx, d); err != nil {
			t.Fatal(err)
		}
		applied, err := s.ApplyWikiDraft(ctx, d.ID, "admin")
		if err != nil {
			t.Fatalf("apply: %v", err)
		}
		if applied.PublishedCommit == "" || applied.PublishedCommit == base {
			t.Fatalf("apply did not create a new commit: %+v", applied)
		}
		got, _ := st.GetKnowledge(ctx, k.ID)
		if got.Summary != "patched summary" || got.Version != 2 {
			t.Fatalf("after apply = %+v", got)
		}
		rolled, err := s.RollbackWikiPatch(ctx, d.ID, "admin")
		if err != nil {
			t.Fatalf("rollback: %v", err)
		}
		if rolled.Status != "rolled_back" {
			t.Fatalf("rollback draft status = %q", rolled.Status)
		}
		content, tip := wikiNodeContent(t, s, k.NodeID)
		if tip != base || !strings.Contains(content, "wiki v1 body") {
			t.Fatalf("wiki not restored: tip=%s content=%q", tip, content)
		}
		got, _ = st.GetKnowledge(ctx, k.ID)
		if got.Summary != "before patch summary" || got.Version != 1 || got.Status != "active" {
			t.Fatalf("knowledge not restored: %+v", got)
		}
		chunks, _ := st.GetKnowledgeChunks(ctx, k.ID)
		if chunks[0].Content != "before patch summary" || chunks[0].ContentHash != sha256Hex([]byte("before patch summary")) {
			t.Fatalf("chunk 0 not restored: %+v", chunks[0])
		}
		versions, _ := st.ListKnowledgeVersions(ctx, k.ID)
		if len(versions) != 1 {
			t.Fatalf("knowledge_version not trimmed on rollback: %+v", versions)
		}
		indexed, _ := fake.snapshot()
		foundRestored := false
		for _, c := range indexed {
			if c.KnowledgeID == k.ID && c.Text == "before patch summary" {
				foundRestored = true
			}
		}
		if !foundRestored {
			t.Fatalf("rollback did not re-index the restored summary: %+v", indexed)
		}
		if !wikiAuditExists(t, st, "wiki_rollback", d.ID) {
			t.Fatal("missing wiki_rollback audit")
		}
		// A rolled-back patch cannot be rolled back twice.
		if _, err := s.RollbackWikiPatch(ctx, d.ID, "admin"); !errors.Is(err, ErrDraftState) {
			t.Fatalf("second rollback error = %v, want ErrDraftState", err)
		}
	})

	t.Run("create patch rollback removes node and unpublishes", func(t *testing.T) {
		s, st, acl := testService(t)
		fake := &wikiSearchRecorder{}
		s.Search = fake
		k := seedWikiKnowledge(t, s, domain.Knowledge{ID: "k_rb_create", Title: "Rollback create", Summary: "create summary", ACLPolicyID: acl, Status: "active", Confidence: 0.9}, nil)
		d, err := s.GenerateWikiPatch(ctx, k.ID, domain.WikiPatchCreate, "admin", "run_rb_create")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.ApplyWikiDraft(ctx, d.ID, "admin"); err != nil {
			t.Fatalf("apply create: %v", err)
		}
		rolled, err := s.RollbackWikiPatch(ctx, d.ID, "admin")
		if err != nil {
			t.Fatalf("rollback create: %v", err)
		}
		if rolled.Status != "rolled_back" {
			t.Fatalf("rolled back create status = %q", rolled.Status)
		}
		if _, _, err := s.Wiki.Read(k.NodeID); !errors.Is(err, wiki.ErrNotFound) {
			t.Fatalf("create rollback left wiki node readable: err=%v", err)
		}
		got, _ := st.GetKnowledge(ctx, k.ID)
		if got.Status != "provisional" || got.Version != 1 || got.Summary != "create summary" {
			t.Fatalf("knowledge after create rollback = %+v", got)
		}
		_, deleted := fake.snapshot()
		if !hasString(deleted, k.ID) {
			t.Fatalf("create rollback did not deindex: %v", deleted)
		}
	})

	t.Run("merge patch rollback restores primary and merged targets", func(t *testing.T) {
		s, st, acl := testService(t)
		fake := &wikiSearchRecorder{}
		s.Search = fake
		old := seedWikiKnowledge(t, s, domain.Knowledge{ID: "k_rb_merge_old", Title: "Rollback merge", Summary: "old merged body", ACLPolicyID: acl, Status: "active", Confidence: 0.9, CreatedAt: "2026-01-01T00:00:00Z", UpdatedAt: "2026-01-01T00:00:00Z"}, nil)
		newer := seedWikiKnowledge(t, s, domain.Knowledge{ID: "k_rb_merge_new", Title: "Rollback merge", Summary: "new merged body", ACLPolicyID: acl, Status: "active", Confidence: 0.9}, nil)
		oldTip := writeWikiPage(t, s, old.NodeID, "# Rollback merge\n\nold merged body\n")
		newTip := writeWikiPage(t, s, newer.NodeID, "# Rollback merge\n\nnew merged body\n")
		d, err := s.GenerateWikiPatch(ctx, newer.ID, domain.WikiPatchMerge, "admin", "run_rb_merge")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.ApplyWikiDraft(ctx, d.ID, "admin"); err != nil {
			t.Fatalf("apply merge: %v", err)
		}
		if _, err := s.RollbackWikiPatch(ctx, d.ID, "admin"); err != nil {
			t.Fatalf("rollback merge: %v", err)
		}
		gotOld, _ := st.GetKnowledge(ctx, old.ID)
		if gotOld.Status != "active" || gotOld.Version != 1 || gotOld.Summary != "old merged body" {
			t.Fatalf("merge rollback primary = %+v", gotOld)
		}
		gotNew, _ := st.GetKnowledge(ctx, newer.ID)
		if gotNew.Status != "active" || gotNew.Version != 1 || gotNew.Summary != "new merged body" {
			t.Fatalf("merge rollback target = %+v", gotNew)
		}
		_, tipOld := wikiNodeContent(t, s, old.NodeID)
		if tipOld != oldTip {
			t.Fatalf("primary wiki not rolled back: %s want %s", tipOld, oldTip)
		}
		_, tipNew := wikiNodeContent(t, s, newer.NodeID)
		if tipNew != newTip {
			t.Fatalf("merged target wiki not restored: %s want %s", tipNew, newTip)
		}
		indexed, _ := fake.snapshot()
		restoredOld, restoredNew := false, false
		for _, c := range indexed {
			if c.KnowledgeID == old.ID && c.Text == "old merged body" {
				restoredOld = true
			}
			if c.KnowledgeID == newer.ID && c.Text == "new merged body" {
				restoredNew = true
			}
		}
		if !restoredOld || !restoredNew {
			t.Fatalf("merge rollback did not re-index restored pages: %+v", indexed)
		}
	})
}

func TestWikiDraftApproveRejectLifecycle(t *testing.T) {
	ctx := context.Background()
	s, st, acl := testService(t)
	k := seedWikiKnowledge(t, s, domain.Knowledge{ID: "k_life", Title: "Lifecycle page", Summary: "lifecycle summary", ACLPolicyID: acl, Status: "active", Confidence: 0.9}, nil)
	writeWikiPage(t, s, k.NodeID, "# Lifecycle page\n\nold lifecycle body\n")

	held, err := s.GenerateWikiPatch(ctx, k.ID, domain.WikiPatchUpdate, "admin", "run_life")
	if err != nil {
		t.Fatal(err)
	}
	if held.Status != "hold" || held.DecisionTicketID == "" {
		t.Fatalf("expected held draft, got %+v", held)
	}
	approved, err := s.ApproveWikiDraft(ctx, held.ID, "reviewer")
	if err != nil {
		t.Fatal(err)
	}
	if approved.Status != "approved" {
		t.Fatalf("approved status = %q", approved.Status)
	}
	ticket, _ := st.GetDecisionTicket(ctx, held.DecisionTicketID)
	if ticket.Status != "approved" || ticket.DecidedBy != "reviewer" {
		t.Fatalf("approved ticket = %+v", ticket)
	}
	if !wikiAuditExists(t, st, "wiki_patch_approved", held.ID) {
		t.Fatal("missing wiki_patch_approved audit")
	}
	published, err := s.ApplyWikiDraft(ctx, held.ID, "reviewer")
	if err != nil || published.Status != "published" {
		t.Fatalf("apply approved draft = %+v err=%v", published, err)
	}

	// Reject path on a fresh held draft.
	k2 := seedWikiKnowledge(t, s, domain.Knowledge{ID: "k_life2", Title: "Reject page", Summary: "reject summary", ACLPolicyID: acl, Status: "active", Confidence: 0.9}, nil)
	writeWikiPage(t, s, k2.NodeID, "# Reject page\n\nold reject body\n")
	held2, err := s.GenerateWikiPatch(ctx, k2.ID, domain.WikiPatchUpdate, "admin", "run_life")
	if err != nil {
		t.Fatal(err)
	}
	rejected, err := s.RejectWikiDraft(ctx, held2.ID, "reviewer")
	if err != nil {
		t.Fatal(err)
	}
	if rejected.Status != "rejected" {
		t.Fatalf("rejected status = %q", rejected.Status)
	}
	ticket2, _ := st.GetDecisionTicket(ctx, held2.DecisionTicketID)
	if ticket2.Status != "rejected" || ticket2.DecidedBy != "reviewer" {
		t.Fatalf("rejected ticket = %+v", ticket2)
	}
	if !wikiAuditExists(t, st, "wiki_patch_rejected", held2.ID) {
		t.Fatal("missing wiki_patch_rejected audit")
	}
	if _, err := s.ApplyWikiDraft(ctx, held2.ID, "reviewer"); !errors.Is(err, ErrDraftState) {
		t.Fatalf("apply rejected draft error = %v, want ErrDraftState", err)
	}
	// Rejected drafts do not modify knowledge/wiki.
	got, _ := st.GetKnowledge(ctx, k2.ID)
	if got.Summary != "reject summary" || got.Version != 1 {
		t.Fatalf("rejected draft changed knowledge: %+v", got)
	}
}

func TestRunWikiMaintenanceLLMAutoSelectsAndPublishesAllPatchTypes(t *testing.T) {
	ctx := context.Background()
	s, st, acl := testService(t)
	fake := &wikiSearchRecorder{}
	s.Search = fake
	srv, _ := newWikiLLMStub(t, wikiReply(nil))
	s.LLM = llm.NewClient(llm.Config{APIBase: srv.URL})
	installWikiTestPlan(t, s, "delivery", nil)

	events := []string{}
	record := func(id string) {
		if err := s.RecordWikiChange(ctx, id, "update", "proj", "delivery"); err != nil {
			t.Fatal(err)
		}
		events = append(events, id)
	}

	// Create (missing node)
	createK := seedWikiKnowledge(t, s, domain.Knowledge{ID: "k_m_create", Title: "Maintenance create", Summary: "maintenance create summary", ACLPolicyID: acl, Status: "active", Confidence: 0.9}, nil)
	record(createK.ID)

	// Expire (valid_to in the past)
	past := "2025-01-01T00:00:00Z"
	expireK := seedWikiKnowledge(t, s, domain.Knowledge{ID: "k_m_expire", Title: "Maintenance expire", Summary: "maintenance expire summary", ACLPolicyID: acl, Status: "active", Confidence: 0.9, ValidTo: &past}, nil)
	writeWikiPage(t, s, expireK.NodeID, "# Maintenance expire\n\nold expire page\n")
	record(expireK.ID)

	// Conflict (open conflict with peer)
	conflictK := seedWikiKnowledge(t, s, domain.Knowledge{ID: "k_m_conflict", Title: "Maintenance conflict", Summary: "maintenance conflict summary", ACLPolicyID: acl, Status: "active", Confidence: 0.9}, nil)
	conflictPeer := seedWikiKnowledge(t, s, domain.Knowledge{ID: "k_m_conflict_peer", Title: "Maintenance conflict peer", Summary: "peer statement", ACLPolicyID: acl, Status: "active", Confidence: 0.9}, nil)
	writeWikiPage(t, s, conflictK.NodeID, "# Maintenance conflict\n\nold conflict page\n")
	if err := st.InsertKnowledgeConflict(ctx, domain.KnowledgeConflict{ID: "kc_m", KnowledgeID: conflictK.ID, OtherKnowledgeID: conflictPeer.ID, ProjectID: "proj", KnowledgeDomain: "delivery", ConflictType: "contradiction", DetectedBy: "rule", Status: "open", Reason: "contradiction", CreatedAt: domain.Now()}); err != nil {
		t.Fatal(err)
	}
	record(conflictK.ID)

	// Merge (duplicate duplicate title, event on newer item)
	mergeOld := seedWikiKnowledge(t, s, domain.Knowledge{ID: "k_m_merge_old", Title: "Maintenance merge", Summary: "merge old facts", ACLPolicyID: acl, Status: "active", Confidence: 0.9, CreatedAt: "2026-01-01T00:00:00Z", UpdatedAt: "2026-01-01T00:00:00Z"}, nil)
	mergeNew := seedWikiKnowledge(t, s, domain.Knowledge{ID: "k_m_merge_new", Title: "Maintenance merge", Summary: "merge new facts", ACLPolicyID: acl, Status: "active", Confidence: 0.9}, nil)
	writeWikiPage(t, s, mergeOld.NodeID, "# Maintenance merge\n\nold merge page\n")
	writeWikiPage(t, s, mergeNew.NodeID, "# Maintenance merge\n\nnew merge page\n")
	record(mergeNew.ID)

	// Correct (rejected search feedback)
	correctK := seedWikiKnowledge(t, s, domain.Knowledge{ID: "k_m_correct", Title: "Maintenance correct", Summary: "maintenance correct summary", ACLPolicyID: acl, Status: "active", Confidence: 0.9}, nil)
	writeWikiPage(t, s, correctK.NodeID, "# Maintenance correct\n\nold correct page\n")
	if err := st.ReplaceSearchFeedback(ctx, "srch_m", []domain.SearchFeedback{{ID: "sf_m", KnowledgeID: correctK.ID, Verdict: "rejected", TaskOutcome: "failed", Note: "stale answer", Actor: "agent", CreatedAt: domain.Now(), UpdatedAt: domain.Now()}}); err != nil {
		t.Fatal(err)
	}
	record(correctK.ID)

	// Link (explicit edge)
	linkK := seedWikiKnowledge(t, s, domain.Knowledge{ID: "k_m_link", Title: "Maintenance link", Summary: "maintenance link summary", ACLPolicyID: acl, Status: "active", Confidence: 0.9}, nil)
	linkPeer := seedWikiKnowledge(t, s, domain.Knowledge{ID: "k_m_link_peer", Title: "Maintenance link peer", Summary: "peer page summary", ACLPolicyID: acl, Status: "active", Confidence: 0.9}, nil)
	writeWikiPage(t, s, linkK.NodeID, "# Maintenance link\n\nold link page\n")
	if err := st.UpsertActivationEdge(ctx, domain.ActivationEdge{SrcID: linkK.ID, DstID: linkPeer.ID, EdgeType: "explicit_link", Weight: 0.8, Source: "manual", UpdatedAt: domain.Now()}); err != nil {
		t.Fatal(err)
	}
	record(linkK.ID)

	// Update (plain existing page)
	updateK := seedWikiKnowledge(t, s, domain.Knowledge{ID: "k_m_update", Title: "Maintenance update", Summary: "maintenance update summary", ACLPolicyID: acl, Status: "active", Confidence: 0.9}, nil)
	writeWikiPage(t, s, updateK.NodeID, "# Maintenance update\n\nold update page\n")
	record(updateK.ID)

	agePendingWikiChanges(t, st)
	n, err := s.RunWikiMaintenance(ctx)
	if err != nil {
		t.Fatalf("RunWikiMaintenance: %v", err)
	}
	// Two non-event active knowledge items (the conflict peer and the link
	// peer) have no wiki node yet, so the reconciliation baseline publishes
	// them in addition to the seven event-driven patches.
	if n != len(events)+2 {
		t.Fatalf("RunWikiMaintenance count = %d, want %d (patches + 2 reconciled)", n, len(events)+2)
	}
	drafts, err := st.ListWikiDrafts(ctx, "", 200)
	if err != nil {
		t.Fatal(err)
	}
	if len(drafts) != len(events) {
		t.Fatalf("drafts created = %d, want %d: %+v", len(drafts), len(events), drafts)
	}
	byType := map[string]domain.WikiDraft{}
	for _, d := range drafts {
		if d.Status != "published" {
			t.Fatalf("LLM-driven maintenance draft %s (%s) status = %q, want published", d.ID, d.PatchType, d.Status)
		}
		byType[d.PatchType] = d
	}
	for _, pt := range []string{domain.WikiPatchCreate, domain.WikiPatchExpire, domain.WikiPatchConflict, domain.WikiPatchMerge, domain.WikiPatchCorrect, domain.WikiPatchLink, domain.WikiPatchUpdate} {
		if _, ok := byType[pt]; !ok {
			t.Fatalf("maintenance did not generate patch type %s; got %v", pt, byType)
		}
	}
	// Create published the missing node.
	if content, _ := wikiNodeContent(t, s, createK.NodeID); !strings.Contains(content, "LLM created page") {
		t.Fatalf("maintenance Create content = %q", content)
	}
	// Expire transitioned and deindexed.
	gotExpire, _ := st.GetKnowledge(ctx, expireK.ID)
	if gotExpire.Status != "expired" {
		t.Fatalf("maintenance expire status = %q", gotExpire.Status)
	}
	// Conflict was resolved by the applied conflict patch.
	conflict, _ := st.GetKnowledgeConflict(ctx, "kc_m")
	if conflict.Status != "resolved" || conflict.Resolution != "wiki_patch" {
		t.Fatalf("maintenance conflict = %+v", conflict)
	}
	// Merge superseded the newer duplicate and kept the older canonical page.
	gotMergeNew, _ := st.GetKnowledge(ctx, mergeNew.ID)
	if gotMergeNew.Status != "superseded" {
		t.Fatalf("maintenance merge target status = %q", gotMergeNew.Status)
	}
	// Update/Link/Correct wrote LLM content back.
	gotUpdate, _ := st.GetKnowledge(ctx, updateK.ID)
	if !strings.Contains(gotUpdate.Summary, "LLM Update content") {
		t.Fatalf("maintenance update summary = %q", gotUpdate.Summary)
	}
	gotLink, _ := st.GetKnowledge(ctx, linkK.ID)
	if !strings.Contains(gotLink.Summary, "## Related links") {
		t.Fatalf("maintenance link summary = %q", gotLink.Summary)
	}
	gotCorrect, _ := st.GetKnowledge(ctx, correctK.ID)
	if !strings.Contains(gotCorrect.Summary, "LLM Correct content") {
		t.Fatalf("maintenance correct summary = %q", gotCorrect.Summary)
	}
	// The reconciliation baseline published the two previously-missing peer
	// nodes and, like any publishWiki, queued their change events.
	pending, _ := st.ListPendingWikiChangeEvents(ctx, 50)
	if len(pending) != 2 {
		t.Fatalf("maintenance left %d pending events, want 2 (reconciled peers)", len(pending))
	}
	for _, e := range pending {
		if e.KnowledgeID != conflictPeer.ID && e.KnowledgeID != linkPeer.ID {
			t.Fatalf("unexpected pending event after maintenance: %+v", e)
		}
	}
	if !wikiAuditExists(t, st, "wiki_run_start", "") || !wikiAuditExists(t, st, "wiki_run_done", "") {
		t.Fatal("missing run audit entries")
	}
	if !wikiAuditExistsDetail(t, st, "wiki_run_done", "patches=7") {
		t.Fatal("wiki_run_done audit does not record patch count")
	}
}

func TestRunWikiMaintenanceHoldsDeterministicFallbacksForReview(t *testing.T) {
	ctx := context.Background()
	s, st, acl := testService(t)
	fake := &wikiSearchRecorder{}
	s.Search = fake
	s.LLM = nil // no LLM: deterministic fallback must be held, not published
	installWikiTestPlan(t, s, "delivery", nil)

	missing := seedWikiKnowledge(t, s, domain.Knowledge{ID: "k_hold_create", Title: "Held create", Summary: "held create summary", ACLPolicyID: acl, Status: "active", Confidence: 0.9}, nil)
	update := seedWikiKnowledge(t, s, domain.Knowledge{ID: "k_hold_update", Title: "Held update", Summary: "held update summary", ACLPolicyID: acl, Status: "active", Confidence: 0.9}, nil)
	updateTip := writeWikiPage(t, s, update.NodeID, "# Held update\n\nuntouched old body\n")
	if err := s.RecordWikiChange(ctx, missing.ID, "update", "proj", "delivery"); err != nil {
		t.Fatal(err)
	}
	if err := s.RecordWikiChange(ctx, update.ID, "update", "proj", "delivery"); err != nil {
		t.Fatal(err)
	}

	agePendingWikiChanges(t, st)
	n, err := s.RunWikiMaintenance(ctx)
	if err != nil {
		t.Fatalf("RunWikiMaintenance: %v", err)
	}
	if n != 2 {
		t.Fatalf("maintenance count = %d, want 2 drafts", n)
	}
	drafts, _ := st.ListWikiDrafts(ctx, "", 200)
	if len(drafts) != 2 {
		t.Fatalf("drafts = %d, want 2", len(drafts))
	}
	for _, d := range drafts {
		if d.Status != "hold" {
			t.Fatalf("deterministic draft %s status = %q, want hold", d.PatchType, d.Status)
		}
		if d.DecisionTicketID == "" {
			t.Fatalf("held draft %s has no ticket", d.ID)
		}
	}
	tickets, _ := st.ListDecisionTickets(ctx, "open", 100)
	wikiTickets := 0
	for _, t := range tickets {
		if t.Kind == "wiki_maintenance" {
			wikiTickets++
		}
	}
	if wikiTickets != 2 {
		t.Fatalf("open wiki_maintenance tickets = %d, want 2", wikiTickets)
	}
	// The held Create draft must not be published directly or via reconciliation.
	if _, exists := s.wikiCurrentContent(missing.NodeID); exists {
		t.Fatalf("held Create draft bypassed review: wiki node %s exists", missing.NodeID)
	}
	// The held Update draft leaves the formal page untouched.
	content, tip := wikiNodeContent(t, s, update.NodeID)
	if tip != updateTip || !strings.Contains(content, "untouched old body") {
		t.Fatalf("held Update draft changed wiki: tip=%s content=%q", tip, content)
	}
	indexed, _ := fake.snapshot()
	if len(indexed) != 0 {
		t.Fatalf("held drafts indexed content: %+v", indexed)
	}
	// A second run without new events must not publish the held Create node.
	agePendingWikiChanges(t, st)
	if _, err := s.RunWikiMaintenance(ctx); err != nil {
		t.Fatalf("second RunWikiMaintenance: %v", err)
	}
	if _, exists := s.wikiCurrentContent(missing.NodeID); exists {
		t.Fatalf("second maintenance run bypassed held Create draft")
	}
	// A human can still take over the held draft manually.
	for _, d := range drafts {
		if d.PatchType != domain.WikiPatchCreate {
			continue
		}
		applied, err := s.ApplyWikiDraft(ctx, d.ID, "reviewer")
		if err != nil || applied.Status != "published" {
			t.Fatalf("manual apply of held draft = %+v err=%v", applied, err)
		}
	}
}

func TestRunWikiMaintenanceRespectsAutoPublishFalse(t *testing.T) {
	ctx := context.Background()
	s, st, acl := testService(t)
	s.Search = &wikiSearchRecorder{}
	srv, _ := newWikiLLMStub(t, wikiReply(nil))
	s.LLM = llm.NewClient(llm.Config{APIBase: srv.URL})
	installWikiTestPlan(t, s, "delivery", func(p *WikiMaintenancePlanConfig) {
		p.RiskPolicy.AutoPublish = false
	})
	k := seedWikiKnowledge(t, s, domain.Knowledge{ID: "k_noauto", Title: "No auto page", Summary: "no auto summary", ACLPolicyID: acl, Status: "active", Confidence: 0.9}, nil)
	tip := writeWikiPage(t, s, k.NodeID, "# No auto page\n\nold no-auto body\n")
	if err := s.RecordWikiChange(ctx, k.ID, "update", "proj", "delivery"); err != nil {
		t.Fatal(err)
	}
	agePendingWikiChanges(t, st)
	if _, err := s.RunWikiMaintenance(ctx); err != nil {
		t.Fatal(err)
	}
	drafts, _ := st.ListWikiDrafts(ctx, "", 100)
	if len(drafts) != 1 || drafts[0].Status != "draft" {
		t.Fatalf("auto_publish=false drafts = %+v, want one draft pending review", drafts)
	}
	if drafts[0].DecisionTicketID != "" {
		t.Fatalf("auto_publish=false draft should not be held with a ticket: %+v", drafts[0])
	}
	content, gotTip := wikiNodeContent(t, s, k.NodeID)
	if gotTip != tip || !strings.Contains(content, "old no-auto body") {
		t.Fatalf("auto_publish=false published content: tip=%s content=%q", gotTip, content)
	}
	applied, err := s.ApplyWikiDraft(ctx, drafts[0].ID, "reviewer")
	if err != nil || applied.Status != "published" {
		t.Fatalf("manual apply after auto_publish=false = %+v err=%v", applied, err)
	}
}

func TestWikiRiskConfidenceGateFollowsMVPSettingDynamically(t *testing.T) {
	ctx := context.Background()
	s, _, acl := testService(t)
	s.Search = &wikiSearchRecorder{}
	srv, _ := newWikiLLMStub(t, wikiReply(map[string]any{"confidence": 0.6}))
	s.LLM = llm.NewClient(llm.Config{APIBase: srv.URL})

	setReusable := func(v float64) {
		t.Helper()
		cfg := s.MVP
		cfg.ReusableMinConfidence = v
		if err := s.SetMVPConfig(ctx, cfg, "admin"); err != nil {
			t.Fatalf("SetMVPConfig(reusable_min_confidence=%v): %v", v, err)
		}
	}
	makeKnowledge := func(id string) domain.Knowledge {
		t.Helper()
		writeWikiPage(t, s, id, "# Page "+id+"\n\nold page\n")
		return seedWikiKnowledge(t, s, domain.Knowledge{
			ID: id, NodeID: id, Title: "Page " + id, Summary: "summary " + id,
			ProjectID: "proj", KnowledgeDomain: "delivery", ACLPolicyID: acl,
			Status: "active", Confidence: 0.6,
		}, []domain.Evidence{{ID: "ev_" + id, EvidenceType: "manual", RefPath: "test:" + id, Quote: "seed quote"}})
	}

	// 1) No saved plan: the MVP setting is the fallback confidence gate.
	// A knowledge item at 0.60 passes when reusable_min_confidence is 0.50.
	setReusable(0.5)
	k1 := makeKnowledge("k_dyn_fallback_pass")
	d1, err := s.GenerateWikiPatch(ctx, k1.ID, domain.WikiPatchUpdate, "admin", "run_dyn1")
	if err != nil {
		t.Fatalf("GenerateWikiPatch fallback pass: %v", err)
	}
	if d1.Status != "draft" {
		t.Fatalf("with reusable_min_confidence=0.5 status=%q reason=%q, want draft", d1.Status, d1.Reason)
	}

	// 2) Raising the same dynamic setting holds the next 0.60 candidate, and
	// the ticket reason identifies the Wiki-M risk policy, domain and source.
	setReusable(0.7)
	k2 := makeKnowledge("k_dyn_fallback_hold")
	d2, err := s.GenerateWikiPatch(ctx, k2.ID, domain.WikiPatchUpdate, "admin", "run_dyn2")
	if err != nil {
		t.Fatalf("GenerateWikiPatch fallback hold: %v", err)
	}
	if d2.Status != "hold" || !strings.Contains(d2.Reason, "below min_confidence 0.70") ||
		!strings.Contains(d2.Reason, "Wiki-M risk policy") || !strings.Contains(d2.Reason, "default plan") {
		t.Fatalf("MVP fallback hold = status %q reason %q", d2.Status, d2.Reason)
	}

	// 3) A saved per-domain plan overrides the MVP fallback in both directions.
	installWikiTestPlan(t, s, "delivery", func(p *WikiMaintenancePlanConfig) { p.RiskPolicy.MinConfidence = 0.5 })
	k3 := makeKnowledge("k_dyn_plan_pass")
	d3, err := s.GenerateWikiPatch(ctx, k3.ID, domain.WikiPatchUpdate, "admin", "run_dyn3")
	if err != nil {
		t.Fatalf("GenerateWikiPatch plan pass: %v", err)
	}
	if d3.Status != "draft" {
		t.Fatalf("saved plan min_confidence=0.5 status=%q reason=%q, want draft", d3.Status, d3.Reason)
	}

	installWikiTestPlan(t, s, "delivery", func(p *WikiMaintenancePlanConfig) { p.RiskPolicy.MinConfidence = 0.8 })
	k4 := makeKnowledge("k_dyn_plan_hold")
	d4, err := s.GenerateWikiPatch(ctx, k4.ID, domain.WikiPatchUpdate, "admin", "run_dyn4")
	if err != nil {
		t.Fatalf("GenerateWikiPatch plan hold: %v", err)
	}
	if d4.Status != "hold" || !strings.Contains(d4.Reason, "below min_confidence 0.80") ||
		!strings.Contains(d4.Reason, "saved plan") {
		t.Fatalf("saved plan hold = status %q reason %q", d4.Status, d4.Reason)
	}
}
