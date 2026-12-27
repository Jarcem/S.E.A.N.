package service

import (
	"context"
	"testing"
	"time"

	"github.com/Jarcem/S.E.A.N/internal/backend"
	"github.com/Jarcem/S.E.A.N/internal/domain"
)

// TestSearchLanceDBPostIDFiltering verifies that SearchOptions.PostID is
// enforced on LanceDB hits after rehydration, independently of project/domain,
// and that an empty PostID does not filter.
func TestSearchLanceDBPostIDFiltering(t *testing.T) {
	ctx := context.Background()
	s, st, acl := testService(t)
	fixtures := []governanceFixture{
		{id: "k_post_one", acl: acl, project: "proj", domain: "delivery", post: "post-one"},
		{id: "k_post_two", acl: acl, project: "proj", domain: "delivery", post: "post-two"},
		{id: "k_no_post", acl: acl, project: "proj", domain: "delivery"},
		{id: "k_other_scope_post_one", acl: acl, project: "other-proj", domain: "other-domain", post: "post-one"},
	}
	hits := make([]backend.SearchHit, 0, len(fixtures))
	for _, f := range fixtures {
		seedGovernanceKnowledge(t, st, f)
		hits = append(hits, governanceSearchHit(f.id, 0.9, 0.8))
	}
	fake := &governanceFakeBackend{hits: hits}
	s.Search = fake
	off := false

	cases := []struct {
		name    string
		opts    SearchOptions
		wantIDs []string
	}{
		{
			name:    "post-one scoped",
			opts:    SearchOptions{TopK: 10, ProjectID: "proj", KnowledgeDomain: "delivery", PostID: "post-one", ActivationEnabled: &off},
			wantIDs: []string{"k_post_one"},
		},
		{
			name:    "post-two scoped",
			opts:    SearchOptions{TopK: 10, ProjectID: "proj", KnowledgeDomain: "delivery", PostID: "post-two", ActivationEnabled: &off},
			wantIDs: []string{"k_post_two"},
		},
		{
			name:    "empty post does not filter",
			opts:    SearchOptions{TopK: 10, ProjectID: "proj", KnowledgeDomain: "delivery", ActivationEnabled: &off},
			wantIDs: []string{"k_post_one", "k_post_two", "k_no_post"},
		},
		{
			name:    "unknown post yields nothing",
			opts:    SearchOptions{TopK: 10, ProjectID: "proj", KnowledgeDomain: "delivery", PostID: "post-missing", ActivationEnabled: &off},
			wantIDs: nil,
		},
		{
			name:    "post filter applies with empty project and domain scope",
			opts:    SearchOptions{TopK: 10, PostID: "post-one", ActivationEnabled: &off},
			wantIDs: []string{"k_post_one", "k_other_scope_post_one"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resp, err := s.SearchKnowledge(ctx, "post id parity query", tc.opts, []string{acl})
			if err != nil {
				t.Fatalf("search: %v", err)
			}
			got := searchResultIDSet(resp)
			if len(got) != len(tc.wantIDs) {
				t.Fatalf("result ids = %v, want %v", searchResultIDs(resp), tc.wantIDs)
			}
			for _, id := range tc.wantIDs {
				if _, ok := got[id]; !ok {
					t.Fatalf("missing result %s in %v", id, searchResultIDs(resp))
				}
			}
		})
	}
}

// TestSearchLanceDBPostIDActivationScopes verifies post_id is part of the
// activation governance mask: a disallowed post cannot seed propagation, and
// an activation-only target in another post is never surfaced.
func TestSearchLanceDBPostIDActivationScopes(t *testing.T) {
	ctx := context.Background()
	s, st, acl := testService(t)

	seedBad := seedGovernanceKnowledge(t, st, governanceFixture{id: "seed_post_two", acl: acl, project: "proj", domain: "delivery", post: "post-two"})
	targetFromBad := seedGovernanceKnowledge(t, st, governanceFixture{id: "target_from_bad_seed", acl: acl, project: "proj", domain: "delivery", post: "post-one"})
	seedGood := seedGovernanceKnowledge(t, st, governanceFixture{id: "seed_post_one", acl: acl, project: "proj", domain: "delivery", post: "post-one"})
	targetBad := seedGovernanceKnowledge(t, st, governanceFixture{id: "target_post_two", acl: acl, project: "proj", domain: "delivery", post: "post-two"})
	targetGood := seedGovernanceKnowledge(t, st, governanceFixture{id: "target_post_one", acl: acl, project: "proj", domain: "delivery", post: "post-one"})

	for _, e := range [][2]string{
		{seedBad.ID, targetFromBad.ID},
		{seedGood.ID, targetBad.ID},
		{seedGood.ID, targetGood.ID},
	} {
		if err := st.UpsertActivationEdge(ctx, domain.ActivationEdge{SrcID: e[0], DstID: e[1], EdgeType: "explicit_link", Weight: 0.8, Source: "test"}); err != nil {
			t.Fatalf("upsert activation edge %s -> %s: %v", e[0], e[1], err)
		}
	}
	setActivationThreshold(t, st, 0.3)
	s.invalidateActivation()

	fake := &governanceFakeBackend{hits: []backend.SearchHit{
		governanceSearchHit(seedBad.ID, 0.9, 0.8),
		governanceSearchHit(seedGood.ID, 0.9, 0.8),
	}}
	s.Search = fake

	resp, err := s.SearchKnowledge(ctx, "post activation query", SearchOptions{TopK: 20, ProjectID: "proj", KnowledgeDomain: "delivery", PostID: "post-one"}, []string{acl})
	if err != nil {
		t.Fatalf("search: %v", err)
	}
	got := searchResultIDSet(resp)
	for _, id := range []string{seedBad.ID, targetFromBad.ID, targetBad.ID} {
		if _, ok := got[id]; ok {
			t.Errorf("disallowed-post result %s leaked: %v", id, searchResultIDs(resp))
		}
	}
	if len(got) != 2 {
		t.Fatalf("result ids = %v, want [%s %s]", searchResultIDs(resp), seedGood.ID, targetGood.ID)
	}
	if _, ok := got[seedGood.ID]; !ok {
		t.Fatalf("missing allowed seed %s in %v", seedGood.ID, searchResultIDs(resp))
	}
	expanded, ok := got[targetGood.ID]
	if !ok {
		t.Fatalf("missing allowed activation-only target %s in %v", targetGood.ID, searchResultIDs(resp))
	}
	if !expanded.ActivationOnly || expanded.ActivationScore <= 0 {
		t.Errorf("target %s should be activation-only, got %+v", targetGood.ID, expanded)
	}
}

// TestSearchEmbeddedPostIDFiltering verifies SearchOptions.PostID filters the
// in-process embedded index path as well.
func TestSearchEmbeddedPostIDFiltering(t *testing.T) {
	ctx := context.Background()
	s, st, acl := testService(t)
	if s.Search != nil {
		t.Fatal("expected embedded search path")
	}
	fixtures := []governanceFixture{
		{id: "e_post_one", acl: acl, project: "proj", domain: "delivery", post: "post-one", content: "zebrapostfilter shared embedded content post one"},
		{id: "e_post_two", acl: acl, project: "proj", domain: "delivery", post: "post-two", content: "zebrapostfilter shared embedded content post two"},
		{id: "e_no_post", acl: acl, project: "proj", domain: "delivery", content: "zebrapostfilter shared embedded content no post"},
	}
	for _, f := range fixtures {
		seedGovernanceKnowledge(t, st, f)
	}
	off := false

	cases := []struct {
		name    string
		post    string
		wantIDs []string
	}{
		{name: "post-one", post: "post-one", wantIDs: []string{"e_post_one"}},
		{name: "post-two", post: "post-two", wantIDs: []string{"e_post_two"}},
		{name: "empty post", post: "", wantIDs: []string{"e_post_one", "e_post_two", "e_no_post"}},
		{name: "unknown post", post: "post-missing", wantIDs: nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resp, err := s.SearchKnowledge(ctx, "zebrapostfilter", SearchOptions{TopK: 10, ProjectID: "proj", KnowledgeDomain: "delivery", PostID: tc.post, ActivationEnabled: &off}, []string{acl})
			if err != nil {
				t.Fatalf("search: %v", err)
			}
			got := searchResultIDSet(resp)
			if len(got) != len(tc.wantIDs) {
				t.Fatalf("result ids = %v, want %v", searchResultIDs(resp), tc.wantIDs)
			}
			for _, id := range tc.wantIDs {
				if _, ok := got[id]; !ok {
					t.Fatalf("missing result %s in %v", id, searchResultIDs(resp))
				}
			}
		})
	}
}

// TestSearchEmbeddedMatchesLanceDBGovernance verifies embedded fallback parity
// for the full governance predicate: records with unparsable valid_to, expired
// valid_to, non-searchable status, other ACL, or out-of-scope project/domain/
// post must be excluded on both paths, and the two paths must agree.
func TestSearchEmbeddedMatchesLanceDBGovernance(t *testing.T) {
	ctx := context.Background()
	s, st, acl := testService(t)
	now := time.Now().UTC()
	past := now.Add(-time.Hour).Format(time.RFC3339Nano)
	future := now.Add(time.Hour).Format(time.RFC3339Nano)
	badTime := "not-a-timestamp"
	content := "zebraparity shared governance content"

	fixtures := []governanceFixture{
		{id: "p_active", acl: acl, project: "proj", domain: "delivery", post: "post-one", content: content},
		{id: "p_provisional", acl: acl, project: "proj", domain: "delivery", post: "post-one", status: "provisional", content: content},
		{id: "p_future", acl: acl, project: "proj", domain: "delivery", post: "post-one", validTo: &future, content: content},
		{id: "p_expired", acl: acl, project: "proj", domain: "delivery", post: "post-one", validTo: &past, content: content},
		{id: "p_invalid_valid_to", acl: acl, project: "proj", domain: "delivery", post: "post-one", validTo: &badTime, content: content},
		{id: "p_rejected", acl: acl, project: "proj", domain: "delivery", post: "post-one", status: "rejected", content: content},
		{id: "p_observed", acl: acl, project: "proj", domain: "delivery", post: "post-one", status: "observed", content: content},
		{id: "p_other_acl", acl: "acl-other", project: "proj", domain: "delivery", post: "post-one", content: content},
		{id: "p_other_project", acl: acl, project: "other-proj", domain: "delivery", post: "post-one", content: content},
		{id: "p_other_domain", acl: acl, project: "proj", domain: "other-domain", post: "post-one", content: content},
		{id: "p_other_post", acl: acl, project: "proj", domain: "delivery", post: "post-two", content: content},
	}
	hits := make([]backend.SearchHit, 0, len(fixtures))
	for _, f := range fixtures {
		seedGovernanceKnowledge(t, st, f)
		hits = append(hits, governanceSearchHit(f.id, 0.9, 0.8))
	}
	opts := SearchOptions{TopK: 20, ProjectID: "proj", KnowledgeDomain: "delivery", PostID: "post-one", SessionID: "sess-parity"}
	off := false
	opts.ActivationEnabled = &off
	want := map[string]bool{"p_active": true, "p_provisional": true, "p_future": true}

	// Embedded path (s.Search is nil for testService).
	embedded, err := s.SearchKnowledge(ctx, "zebraparity", opts, []string{acl})
	if err != nil {
		t.Fatalf("embedded search: %v", err)
	}
	embeddedSet := searchResultIDSet(embedded)
	if len(embeddedSet) != len(want) {
		t.Fatalf("embedded result ids = %v, want %v", searchResultIDs(embedded), []string{"p_active", "p_provisional", "p_future"})
	}
	for id := range want {
		if _, ok := embeddedSet[id]; !ok {
			t.Fatalf("embedded missing allowed result %s in %v", id, searchResultIDs(embedded))
		}
	}
	if _, ok := embeddedSet["p_invalid_valid_to"]; ok {
		t.Fatal("embedded search surfaced knowledge with unparsable valid_to")
	}

	// LanceDB path with a worker that ignores the query scope and returns all
	// candidates; the service must apply the identical predicate.
	fake := &governanceFakeBackend{hits: hits}
	s.Search = fake
	lancedb, err := s.SearchKnowledge(ctx, "zebraparity", opts, []string{acl})
	if err != nil {
		t.Fatalf("lancedb search: %v", err)
	}
	lancedbSet := searchResultIDSet(lancedb)
	if len(lancedbSet) != len(embeddedSet) {
		t.Fatalf("embedded ids %v != lancedb ids %v", searchResultIDs(embedded), searchResultIDs(lancedb))
	}
	for id := range embeddedSet {
		if _, ok := lancedbSet[id]; !ok {
			t.Fatalf("lancedb missing %s present in embedded: embedded=%v lancedb=%v", id, searchResultIDs(embedded), searchResultIDs(lancedb))
		}
	}
}
