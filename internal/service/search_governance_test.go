package service

import (
	"context"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/Jarcem/S.E.A.N/internal/backend"
	"github.com/Jarcem/S.E.A.N/internal/domain"
	"github.com/Jarcem/S.E.A.N/internal/store"
)

// governanceFakeBackend returns a fixed hit list regardless of the query ACLs,
// mirroring a worker that either ignores ACLs or has stale index metadata. The
// service must re-check every hit against the authoritative knowledge record.
type governanceFakeBackend struct {
	hits     []backend.SearchHit
	calls    int
	lastACLs []string
}

func (f *governanceFakeBackend) Index(ctx context.Context, chunks []backend.IndexChunk) error {
	return nil
}

func (f *governanceFakeBackend) Search(ctx context.Context, query backend.SearchQuery) ([]backend.SearchHit, error) {
	f.calls++
	f.lastACLs = append([]string(nil), query.ACLPolicyIDs...)
	return f.hits, nil
}

func (f *governanceFakeBackend) DeleteKnowledge(ctx context.Context, ids []string) error {
	return nil
}

func (f *governanceFakeBackend) Health(ctx context.Context) error { return nil }

type governanceFixture struct {
	id            string
	acl           string
	project       string
	domain        string
	post          string
	status        string
	validTo       *string
	content       string
	sourceSession string
}

// seedGovernanceKnowledge writes knowledge directly through the store (never
// ProposeKnowledge) so the test controls status and validity deterministically.
func seedGovernanceKnowledge(t *testing.T, st *store.Store, f governanceFixture) domain.Knowledge {
	t.Helper()
	id := f.id
	if id == "" {
		id = domain.NewID("kn")
	}
	status := f.status
	if status == "" {
		status = "active"
	}
	now := domain.Now()
	k := domain.Knowledge{
		ID: id, NodeID: id,
		Title: "title " + id, Summary: "summary " + id,
		ProjectID: f.project, KnowledgeDomain: f.domain, PostID: f.post,
		ACLPolicyID: f.acl, Status: status, Confidence: 0.9,
		SourceType: "manual", ValidTo: f.validTo, Version: 1,
		SourceSessionID: f.sourceSession,
		CreatedAt:       now, UpdatedAt: now,
	}
	content := f.content
	if content == "" {
		content = "content " + id
	}
	ch := domain.KnowledgeChunk{ID: id + "_chunk", KnowledgeID: id, ChunkIndex: 0, Content: content, ContentHash: "hash-" + id, ACLPolicyID: f.acl}
	ev := domain.Evidence{ID: id + "_evidence", KnowledgeID: id, ChunkID: ch.ID, EvidenceType: "quote", RefPath: "test/" + id, Quote: "quote " + id}
	if err := st.SaveKnowledgeBundle(context.Background(), k, []domain.KnowledgeChunk{ch}, []domain.Evidence{ev}, "test"); err != nil {
		t.Fatalf("seed knowledge %s: %v", id, err)
	}
	return k
}

func governanceSearchHit(id string, vector, bm25 float64) backend.SearchHit {
	return backend.SearchHit{
		ID:          id + "_chunk",
		KnowledgeID: id,
		Text:        "content " + id,
		Score:       0.9,
		VectorScore: vector,
		BM25Score:   bm25,
		Metadata:    map[string]any{},
	}
}

func searchResultIDSet(resp *SearchResponse) map[string]SearchItem {
	out := make(map[string]SearchItem, len(resp.Results))
	for _, it := range resp.Results {
		out[it.KnowledgeID] = it
	}
	return out
}

func searchResultIDs(resp *SearchResponse) []string {
	ids := make([]string, 0, len(resp.Results))
	for _, it := range resp.Results {
		ids = append(ids, it.KnowledgeID)
	}
	return ids
}

func setActivationThreshold(t *testing.T, st *store.Store, threshold float64) {
	t.Helper()
	ctx := context.Background()
	acfg, err := st.GetActivationConfig(ctx, "global", "global")
	if err != nil {
		t.Fatalf("get activation config: %v", err)
	}
	acfg.Threshold = threshold
	acfg.TraceEnabled = false
	if err := st.UpdateActivationConfig(ctx, acfg); err != nil {
		t.Fatalf("update activation config: %v", err)
	}
}

func TestSearchLanceDBGovernanceFiltersHits(t *testing.T) {
	ctx := context.Background()
	s, st, acl := testService(t)
	now := time.Now().UTC()
	past := now.Add(-time.Hour).Format(time.RFC3339Nano)
	future := now.Add(time.Hour).Format(time.RFC3339Nano)
	badTime := "not-a-timestamp"

	fixtures := []governanceFixture{
		{id: "k_active", acl: acl, project: "proj", domain: "delivery"},
		{id: "k_active_future", acl: acl, project: "proj", domain: "delivery", validTo: &future},
		{id: "k_provisional", acl: acl, project: "proj", domain: "delivery", status: "provisional"},
		{id: "k_rejected", acl: acl, project: "proj", domain: "delivery", status: "rejected"},
		{id: "k_observed", acl: acl, project: "proj", domain: "delivery", status: "observed"},
		{id: "k_expired", acl: acl, project: "proj", domain: "delivery", validTo: &past},
		{id: "k_invalid_valid_to", acl: acl, project: "proj", domain: "delivery", validTo: &badTime},
		{id: "k_other_acl", acl: "acl-other", project: "proj", domain: "delivery"},
		{id: "k_other_project", acl: acl, project: "other-proj", domain: "delivery"},
		{id: "k_other_domain", acl: acl, project: "proj", domain: "other-domain"},
	}
	hits := make([]backend.SearchHit, 0, len(fixtures))
	for _, f := range fixtures {
		seedGovernanceKnowledge(t, st, f)
		hits = append(hits, governanceSearchHit(f.id, 0.9, 0.8))
	}
	fake := &governanceFakeBackend{hits: hits}
	s.Search = fake
	off := false

	resp, err := s.SearchKnowledge(ctx, "governance query", SearchOptions{TopK: 20, ProjectID: "proj", KnowledgeDomain: "delivery", SessionID: "sess-gov", ActivationEnabled: &off}, []string{acl})
	if err != nil {
		t.Fatalf("search: %v", err)
	}
	if fake.calls != 1 {
		t.Fatalf("backend calls = %d, want 1", fake.calls)
	}
	if len(fake.lastACLs) != 1 || fake.lastACLs[0] != acl {
		t.Fatalf("backend ACL filter = %v, want [%s]", fake.lastACLs, acl)
	}

	allowedIDs := []string{"k_active", "k_active_future", "k_provisional"}
	excludedIDs := []string{"k_rejected", "k_observed", "k_expired", "k_invalid_valid_to", "k_other_acl", "k_other_project", "k_other_domain"}
	got := searchResultIDSet(resp)
	if len(got) != len(allowedIDs) {
		t.Fatalf("result ids = %v, want %v", searchResultIDs(resp), allowedIDs)
	}
	for _, id := range allowedIDs {
		it, ok := got[id]
		if !ok {
			t.Fatalf("missing allowed result %s in %v", id, searchResultIDs(resp))
		}
		if it.ACLPolicyID != acl {
			t.Errorf("%s ACLPolicyID = %q, want %q", id, it.ACLPolicyID, acl)
		}
		if it.ProjectID != "proj" || it.KnowledgeDomain != "delivery" {
			t.Errorf("%s scope = (%q,%q), want (proj,delivery)", id, it.ProjectID, it.KnowledgeDomain)
		}
	}
	for _, id := range excludedIDs {
		if _, ok := got[id]; ok {
			t.Errorf("disallowed result %s was returned (results=%v)", id, searchResultIDs(resp))
		}
	}
	if resp.Total != len(allowedIDs) {
		t.Errorf("Total = %d, want %d", resp.Total, len(allowedIDs))
	}
	if got["k_active"].Status != "active" || got["k_provisional"].Status != "provisional" {
		t.Errorf("unexpected statuses: active=%q provisional=%q", got["k_active"].Status, got["k_provisional"].Status)
	}

	// Provisional items are included but down-weighted relative to an otherwise
	// identical active item.
	lowFactor, _ := s.governanceForSearch(ctx)
	activeScore := got["k_active"].Score
	provScore := got["k_provisional"].Score
	if activeScore <= 0 || provScore <= 0 {
		t.Fatalf("scores must be positive: active=%v provisional=%v", activeScore, provScore)
	}
	if want := activeScore * lowFactor; math.Abs(provScore-want) > 1e-9 {
		t.Errorf("provisional score = %v, want active score %v * lowFactor %v = %v", provScore, activeScore, lowFactor, want)
	}
	if provScore >= activeScore {
		t.Errorf("provisional score %v must be lower than active score %v", provScore, activeScore)
	}

	t.Run("project and domain filters apply only when non-empty", func(t *testing.T) {
		resp, err := s.SearchKnowledge(ctx, "governance query", SearchOptions{TopK: 20, SessionID: "sess-gov", ActivationEnabled: &off}, []string{acl})
		if err != nil {
			t.Fatalf("search: %v", err)
		}
		got := searchResultIDSet(resp)
		want := []string{"k_active", "k_active_future", "k_provisional", "k_other_project", "k_other_domain"}
		if len(got) != len(want) {
			t.Fatalf("result ids = %v, want set %v", searchResultIDs(resp), want)
		}
		for _, id := range want {
			if _, ok := got[id]; !ok {
				t.Fatalf("missing %s in %v; empty project/domain scope must not filter those fields", id, searchResultIDs(resp))
			}
		}
	})
}

func TestSearchLanceDBEmptyACLDoesNotCallBackend(t *testing.T) {
	ctx := context.Background()
	s, st, acl := testService(t)
	seedGovernanceKnowledge(t, st, governanceFixture{id: "k_visible", acl: acl, project: "proj", domain: "delivery"})
	fake := &governanceFakeBackend{hits: []backend.SearchHit{governanceSearchHit("k_visible", 0.9, 0.8)}}
	s.Search = fake
	off := false

	checkEmpty := func(name string, resp *SearchResponse, err error) {
		t.Helper()
		if err != nil {
			t.Fatalf("%s: unexpected error: %v", name, err)
		}
		if resp == nil || len(resp.Results) != 0 || resp.Total != 0 || resp.HasMore {
			t.Fatalf("%s: expected empty response, got %+v", name, resp)
		}
	}

	resp, err := s.SearchKnowledge(ctx, "empty acl query", SearchOptions{TopK: 5, ActivationEnabled: &off}, nil)
	checkEmpty("SearchKnowledge nil ACL", resp, err)
	resp, err = s.SearchKnowledge(ctx, "empty acl query", SearchOptions{TopK: 5, ActivationEnabled: &off}, []string{})
	checkEmpty("SearchKnowledge empty ACL", resp, err)
	resp, err = s.searchLanceDB(ctx, "empty acl query", SearchOptions{TopK: 5, ActivationEnabled: &off}, nil)
	checkEmpty("searchLanceDB empty ACL", resp, err)

	if fake.calls != 0 {
		t.Fatalf("backend called %d times for empty ACL input, want 0", fake.calls)
	}

	// Sanity check: the same backend data is reachable once an ACL is supplied.
	resp, err = s.SearchKnowledge(ctx, "empty acl query", SearchOptions{TopK: 5, ActivationEnabled: &off}, []string{acl})
	if err != nil {
		t.Fatalf("authorized search: %v", err)
	}
	if fake.calls != 1 || len(resp.Results) != 1 || resp.Results[0].KnowledgeID != "k_visible" {
		t.Fatalf("authorized search: calls=%d results=%v", fake.calls, searchResultIDs(resp))
	}
}

func TestSearchLanceDBActivationSeedsFiltered(t *testing.T) {
	ctx := context.Background()
	now := time.Now().UTC()
	past := now.Add(-time.Hour).Format(time.RFC3339Nano)
	badTime := "not-a-timestamp"

	cases := []struct {
		name string
		seed governanceFixture
	}{
		{name: "rejected status", seed: governanceFixture{status: "rejected", project: "proj", domain: "delivery"}},
		{name: "observed status", seed: governanceFixture{status: "observed", project: "proj", domain: "delivery"}},
		{name: "expired valid_to", seed: governanceFixture{project: "proj", domain: "delivery", validTo: &past}},
		{name: "unparsable valid_to", seed: governanceFixture{project: "proj", domain: "delivery", validTo: &badTime}},
		{name: "other ACL", seed: governanceFixture{acl: "acl-other", project: "proj", domain: "delivery"}},
		{name: "other project", seed: governanceFixture{project: "other-proj", domain: "delivery"}},
		{name: "other domain", seed: governanceFixture{project: "proj", domain: "other-domain"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s, st, acl := testService(t)
			sf := tc.seed
			sf.id = "bad_seed"
			if sf.acl == "" {
				sf.acl = acl
			}
			seed := seedGovernanceKnowledge(t, st, sf)
			target := seedGovernanceKnowledge(t, st, governanceFixture{id: "allowed_target", acl: acl, project: "proj", domain: "delivery"})
			if err := st.UpsertActivationEdge(ctx, domain.ActivationEdge{SrcID: seed.ID, DstID: target.ID, EdgeType: "explicit_link", Weight: 0.8, Source: "test"}); err != nil {
				t.Fatalf("upsert activation edge: %v", err)
			}
			setActivationThreshold(t, st, 0.3)
			s.invalidateActivation()

			fake := &governanceFakeBackend{hits: []backend.SearchHit{governanceSearchHit(seed.ID, 0.9, 0.8)}}
			s.Search = fake
			resp, err := s.SearchKnowledge(ctx, "seed filtering query", SearchOptions{TopK: 10, ProjectID: "proj", KnowledgeDomain: "delivery"}, []string{acl})
			if err != nil {
				t.Fatalf("search: %v", err)
			}
			if fake.calls != 1 {
				t.Fatalf("backend calls = %d, want 1", fake.calls)
			}
			if len(resp.Results) != 0 {
				t.Fatalf("disallowed seed %q must not be cited or propagate to %q; got results %v", seed.ID, target.ID, searchResultIDs(resp))
			}
		})
	}
}

func TestSearchLanceDBActivationOnlyResultsFiltered(t *testing.T) {
	ctx := context.Background()
	s, st, acl := testService(t)
	now := time.Now().UTC()
	past := now.Add(-time.Hour).Format(time.RFC3339Nano)
	badTime := "not-a-timestamp"

	seed := seedGovernanceKnowledge(t, st, governanceFixture{id: "seed_active", acl: acl, project: "proj", domain: "delivery"})
	targets := []governanceFixture{
		{id: "t_active", acl: acl, project: "proj", domain: "delivery"},
		{id: "t_provisional", acl: acl, project: "proj", domain: "delivery", status: "provisional"},
		{id: "t_rejected", acl: acl, project: "proj", domain: "delivery", status: "rejected"},
		{id: "t_expired", acl: acl, project: "proj", domain: "delivery", validTo: &past},
		{id: "t_invalid", acl: acl, project: "proj", domain: "delivery", validTo: &badTime},
		{id: "t_other_acl", acl: "acl-other", project: "proj", domain: "delivery"},
		{id: "t_other_project", acl: acl, project: "other-proj", domain: "delivery"},
		{id: "t_other_domain", acl: acl, project: "proj", domain: "other-domain"},
	}
	for _, f := range targets {
		seedGovernanceKnowledge(t, st, f)
		if err := st.UpsertActivationEdge(ctx, domain.ActivationEdge{SrcID: seed.ID, DstID: f.id, EdgeType: "explicit_link", Weight: 0.8, Source: "test"}); err != nil {
			t.Fatalf("upsert activation edge %s -> %s: %v", seed.ID, f.id, err)
		}
	}
	setActivationThreshold(t, st, 0.3)
	s.invalidateActivation()

	// Only the allowed seed is a raw hit; every target is reachable solely via
	// spreading activation and must still pass the same governance predicate.
	fake := &governanceFakeBackend{hits: []backend.SearchHit{governanceSearchHit(seed.ID, 0.9, 0.8)}}
	s.Search = fake
	resp, err := s.SearchKnowledge(ctx, "activation only query", SearchOptions{TopK: 20, ProjectID: "proj", KnowledgeDomain: "delivery", SessionID: "sess-gov"}, []string{acl})
	if err != nil {
		t.Fatalf("search: %v", err)
	}
	got := searchResultIDSet(resp)
	want := []string{"seed_active", "t_active", "t_provisional"}
	if len(got) != len(want) {
		t.Fatalf("result ids = %v, want %v", searchResultIDs(resp), want)
	}
	for _, id := range want {
		if _, ok := got[id]; !ok {
			t.Fatalf("missing allowed result %s in %v", id, searchResultIDs(resp))
		}
	}
	for _, id := range []string{"t_rejected", "t_expired", "t_invalid", "t_other_acl", "t_other_project", "t_other_domain"} {
		if _, ok := got[id]; ok {
			t.Errorf("disallowed activation-only result %s was returned (results=%v)", id, searchResultIDs(resp))
		}
	}

	activeOnly := got["t_active"]
	provOnly := got["t_provisional"]
	if !activeOnly.ActivationOnly || activeOnly.VectorScore != 0 || activeOnly.BM25Score != 0 || activeOnly.ActivationScore <= 0 {
		t.Errorf("t_active should be a positive activation-only result, got %+v", activeOnly)
	}
	if !provOnly.ActivationOnly || provOnly.ActivationScore <= 0 {
		t.Errorf("t_provisional should be a positive activation-only result, got %+v", provOnly)
	}
	if activeOnly.ProjectID != "proj" || activeOnly.KnowledgeDomain != "delivery" {
		t.Errorf("activation-only result scope = (%q,%q), want (proj,delivery)", activeOnly.ProjectID, activeOnly.KnowledgeDomain)
	}
	if math.Abs(activeOnly.ActivationScore-provOnly.ActivationScore) > 1e-9 {
		t.Errorf("fixture expects equal activation for targets: active=%v provisional=%v", activeOnly.ActivationScore, provOnly.ActivationScore)
	}
	lowFactor, _ := s.governanceForSearch(ctx)
	if wantScore := activeOnly.Score * lowFactor; math.Abs(provOnly.Score-wantScore) > 1e-9 {
		t.Errorf("provisional activation-only score = %v, want active-only score %v * %v = %v", provOnly.Score, activeOnly.Score, lowFactor, wantScore)
	}
	if provOnly.Score >= activeOnly.Score {
		t.Errorf("provisional activation-only score %v must be below active-only score %v", provOnly.Score, activeOnly.Score)
	}
}

func TestWikiHintInheritsGovernanceFilters(t *testing.T) {
	ctx := context.Background()
	s, st, acl := testService(t)
	now := time.Now().UTC()
	past := now.Add(-time.Hour).Format(time.RFC3339Nano)
	badTime := "not-a-timestamp"

	fixtures := []governanceFixture{
		{id: "wh_active", acl: acl, project: "proj", domain: "delivery"},
		{id: "wh_provisional", acl: acl, project: "proj", domain: "delivery", status: "provisional"},
		{id: "wh_rejected", acl: acl, project: "proj", domain: "delivery", status: "rejected"},
		{id: "wh_expired", acl: acl, project: "proj", domain: "delivery", validTo: &past},
		{id: "wh_invalid", acl: acl, project: "proj", domain: "delivery", validTo: &badTime},
		{id: "wh_other_acl", acl: "acl-other", project: "proj", domain: "delivery"},
		{id: "wh_other_project", acl: acl, project: "other-proj", domain: "delivery"},
		{id: "wh_other_domain", acl: acl, project: "proj", domain: "other-domain"},
	}
	hits := make([]backend.SearchHit, 0, len(fixtures))
	for _, f := range fixtures {
		seedGovernanceKnowledge(t, st, f)
		hits = append(hits, governanceSearchHit(f.id, 0.9, 0.8))
	}
	fake := &governanceFakeBackend{hits: hits}
	s.Search = fake

	res, err := s.WikiHint(ctx, WikiHintInput{Query: "wiki hint query", SessionID: "sess-wh", ProjectID: "proj", KnowledgeDomain: "delivery", Limit: 5, Platform: "test"}, []string{acl}, "key_test")
	if err != nil {
		t.Fatalf("WikiHint: %v", err)
	}
	if fake.calls != 1 {
		t.Fatalf("backend calls = %d, want 1", fake.calls)
	}
	got := make(map[string]bool, len(res.Hints))
	for _, h := range res.Hints {
		got[h.KnowledgeID] = true
		if h.ProjectID != "proj" || h.KnowledgeDomain != "delivery" {
			t.Errorf("hint %s scope = (%q,%q), want (proj,delivery)", h.KnowledgeID, h.ProjectID, h.KnowledgeDomain)
		}
	}
	for _, id := range []string{"wh_active", "wh_provisional"} {
		if !got[id] {
			t.Errorf("missing allowed hint %s; got hints %v", id, res.Hints)
		}
	}
	for _, id := range []string{"wh_rejected", "wh_expired", "wh_invalid", "wh_other_acl", "wh_other_project", "wh_other_domain"} {
		if got[id] {
			t.Errorf("disallowed wiki hint %s was returned", id)
		}
	}
	if len(res.Hints) != 2 {
		t.Fatalf("hint count = %d, want 2 (active + provisional); hints=%+v", len(res.Hints), res.Hints)
	}
	if strings.Contains(res.HintText, "wh_rejected") || strings.Contains(res.HintText, "wh_other_acl") {
		t.Errorf("hint text leaked disallowed knowledge: %s", res.HintText)
	}

	// Empty ACL must fail closed through WikiHint too: no backend call, no hints.
	callsBefore := fake.calls
	empty, err := s.WikiHint(ctx, WikiHintInput{Query: "wiki hint empty acl", ProjectID: "proj", KnowledgeDomain: "delivery", Limit: 5}, nil, "key_test")
	if err != nil {
		t.Fatalf("WikiHint empty ACL: %v", err)
	}
	if len(empty.Hints) != 0 {
		t.Fatalf("empty ACL returned hints: %+v", empty.Hints)
	}
	if fake.calls != callsBefore {
		t.Fatalf("empty ACL called backend: calls %d -> %d", callsBefore, fake.calls)
	}

	// A non-empty but unauthorized ACL may query the backend but yields no hints.
	unauth, err := s.WikiHint(ctx, WikiHintInput{Query: "wiki hint wrong acl", ProjectID: "proj", KnowledgeDomain: "delivery", Limit: 5}, []string{"acl-unknown"}, "key_test")
	if err != nil {
		t.Fatalf("WikiHint unauthorized ACL: %v", err)
	}
	if len(unauth.Hints) != 0 {
		t.Fatalf("unauthorized ACL returned hints: %+v", unauth.Hints)
	}
}
