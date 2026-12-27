package service

import (
	"context"
	"errors"
	"reflect"
	"sort"
	"testing"

	"github.com/Jarcem/S.E.A.N/internal/domain"
	"github.com/Jarcem/S.E.A.N/internal/store"
)

func wikiImpactNodeIDs(items []WikiImpactItem) []string {
	out := make([]string, 0, len(items))
	for _, it := range items {
		out = append(out, it.NodeID)
	}
	return out
}

func wikiImpactItem(t *testing.T, res WikiImpact, nodeID string) WikiImpactItem {
	t.Helper()
	for _, it := range res.Affected {
		if it.NodeID == nodeID {
			return it
		}
	}
	t.Fatalf("node %q not in affected set %v", nodeID, wikiImpactNodeIDs(res.Affected))
	return WikiImpactItem{}
}

func hasString(list []string, want string) bool {
	for _, v := range list {
		if v == want {
			return true
		}
	}
	return false
}

func reasonContains(list []string, substr string) bool {
	for _, v := range list {
		if len(substr) <= len(v) && (v == substr || containsFold(v, substr)) {
			return true
		}
	}
	return false
}

func containsFold(haystack, needle string) bool {
	hl, nl := []rune(haystack), []rune(needle)
	if len(nl) == 0 {
		return true
	}
	for i := 0; i+len(nl) <= len(hl); i++ {
		ok := true
		for j := range nl {
			a, b := hl[i+j], nl[j]
			if a >= 'A' && a <= 'Z' {
				a += 'a' - 'A'
			}
			if b >= 'A' && b <= 'Z' {
				b += 'a' - 'A'
			}
			if a != b {
				ok = false
				break
			}
		}
		if ok {
			return true
		}
	}
	return false
}

func TestAnalyzeWikiImpactRelationsACLAndOrdering(t *testing.T) {
	ctx := context.Background()
	s, st, acl := testService(t)
	acl2, err := st.CreateACL(ctx, "impact-other-acl", "")
	if err != nil {
		t.Fatal(err)
	}
	seed := func(id, project, domainName, sourceDoc, summary, aclID string) domain.Knowledge {
		return seedWikiKnowledge(t, s, domain.Knowledge{
			ID: id, NodeID: id, Title: "Page " + id, Summary: summary,
			ProjectID: project, KnowledgeDomain: domainName, ACLPolicyID: aclID,
			Status: "active", Confidence: 0.9, SourceType: "manual",
			SourceDocumentID: sourceDoc,
		}, nil)
	}
	target := seed("k_target", "proj-a", "delivery", "doc-shared", "target summary", acl)
	linkOut := seed("k_link_out", "proj-link", "other", "", "outgoing link page", acl)
	linkIn := seed("k_link_in", "proj-link", "other", "", "incoming link page", acl)
	sameDoc := seed("k_samedoc", "proj-b", "other", "doc-shared", "same source doc page", acl)
	sameProject := seed("k_sameproject", "proj-a", "delivery", "", "same project and domain page", acl)
	otherProjectSameDomain := seed("k_domain_otherproject", "proj-x", "delivery", "", "same domain only page", acl)
	conflictPeer := seed("k_conflict_peer", "proj-c", "other", "", "conflicting statement", acl)
	otherACL := seed("k_other_acl", "proj-a", "delivery", "doc-shared", "target-like page in another ACL", acl2.ID)
	wikiLinked := seed("k_wikilink", "proj-w", "other", "", "linked from wiki body", acl)
	wikiBacklink := seed("k_backlink", "proj-w", "other", "", "links back to target wiki", acl)

	// explicit_link edges: outgoing, incoming, a feedback edge that must be
	// ignored, and a cross-ACL edge that must stay invisible to impact.
	for _, e := range []domain.ActivationEdge{
		{SrcID: target.ID, DstID: linkOut.ID, EdgeType: "explicit_link", Weight: 0.8, Source: "manual", UpdatedAt: domain.Now()},
		{SrcID: linkIn.ID, DstID: target.ID, EdgeType: "explicit_link", Weight: 0.8, Source: "structure", UpdatedAt: domain.Now()},
		{SrcID: target.ID, DstID: wikiLinked.ID, EdgeType: "explicit_link", Weight: 0.8, Source: "feedback", UpdatedAt: domain.Now()},
		{SrcID: target.ID, DstID: otherACL.ID, EdgeType: "explicit_link", Weight: 0.8, Source: "manual", UpdatedAt: domain.Now()},
	} {
		if err := st.UpsertActivationEdge(ctx, e); err != nil {
			t.Fatal(err)
		}
	}

	// open conflict + decision ticket peers.
	ticket := domain.DecisionTicket{ID: domain.NewID("ticket"), KnowledgeID: conflictPeer.ID, Kind: "conflict", Reason: "contradiction", Status: "open", CreatedBy: "test", CreatedAt: domain.Now()}
	if err := st.CreateDecisionTicket(ctx, ticket); err != nil {
		t.Fatal(err)
	}
	conflict := domain.KnowledgeConflict{ID: domain.NewID("kc"), KnowledgeID: conflictPeer.ID, OtherKnowledgeID: target.ID, ProjectID: "proj-c", KnowledgeDomain: "other", ConflictType: "contradiction", DetectedBy: "rule", Status: "open", DecisionTicketID: ticket.ID, Reason: "statements disagree", CreatedAt: domain.Now()}
	if err := st.InsertKnowledgeConflict(ctx, conflict); err != nil {
		t.Fatal(err)
	}
	// A maintenance ticket on the target itself contributes to the target's reasons.
	targetTicket := domain.DecisionTicket{ID: domain.NewID("ticket"), KnowledgeID: target.ID, Kind: "wiki_maintenance", Reason: "review", Status: "open", CreatedBy: "test", CreatedAt: domain.Now()}
	if err := st.CreateDecisionTicket(ctx, targetTicket); err != nil {
		t.Fatal(err)
	}

	// Wiki content links: target page links to wikiLinked; wikiBacklink page
	// links back to the target. External URLs must not be treated as nodes.
	if _, err := s.Wiki.Write(target.NodeID, "# Page k_target\n\nSee [[k_wikilink]] and [external](https://example.com/wiki/k_link_out).\n", map[string]string{"knowledge_id": target.ID}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Wiki.Write(wikiBacklink.NodeID, "# Page k_backlink\n\nBack to [target](wiki:k_target).\n", map[string]string{"knowledge_id": wikiBacklink.ID}); err != nil {
		t.Fatal(err)
	}

	res, err := s.AnalyzeWikiImpact(ctx, target.ID)
	if err != nil {
		t.Fatal(err)
	}
	if res.Target.NodeID != target.NodeID || res.Target.KnowledgeID != target.ID {
		t.Fatalf("unexpected target: %+v", res.Target)
	}
	if !res.Target.WikiExists || !hasString(res.Target.Relations, WikiImpactDirect) {
		t.Fatalf("target item missing direct/wiki info: %+v", res.Target)
	}
	if !hasString(res.Target.Relations, WikiImpactDecisionTicket) || !reasonContains(res.Target.Reasons, targetTicket.ID) {
		t.Fatalf("target decision ticket not reflected: %+v", res.Target)
	}

	want := []string{"k_backlink", "k_conflict_peer", "k_link_in", "k_link_out", "k_samedoc", "k_sameproject", "k_wikilink"}
	if got := res.AffectedNodeIDs; !reflect.DeepEqual(got, want) {
		t.Fatalf("affected_node_ids = %v, want %v", got, want)
	}
	// Deterministic ordering: affected slice matches sorted node ids.
	if got := wikiImpactNodeIDs(res.Affected); !reflect.DeepEqual(got, want) {
		t.Fatalf("affected not sorted: %v", got)
	}

	out := wikiImpactItem(t, res, linkOut.ID)
	if !hasString(out.Relations, WikiImpactExplicitLink) {
		t.Fatalf("outgoing explicit link relation missing: %+v", out)
	}
	in := wikiImpactItem(t, res, linkIn.ID)
	if !hasString(in.Relations, WikiImpactExplicitLink) || !reasonContains(in.Reasons, "incoming") {
		t.Fatalf("incoming explicit link relation missing: %+v", in)
	}
	doc := wikiImpactItem(t, res, sameDoc.ID)
	if !hasString(doc.Relations, WikiImpactSharedSource) || !reasonContains(doc.Reasons, "doc-shared") {
		t.Fatalf("shared source document relation missing: %+v", doc)
	}
	proj := wikiImpactItem(t, res, sameProject.ID)
	if !hasString(proj.Relations, WikiImpactSameProjectDomain) || !reasonContains(proj.Reasons, "knowledge_version") {
		t.Fatalf("same project/domain relation missing: %+v", proj)
	}
	peer := wikiImpactItem(t, res, conflictPeer.ID)
	if !hasString(peer.Relations, WikiImpactConflict) || !hasString(peer.Relations, WikiImpactDecisionTicket) || !reasonContains(peer.Reasons, ticket.ID) {
		t.Fatalf("conflict peer relations missing: %+v", peer)
	}
	wl := wikiImpactItem(t, res, wikiLinked.ID)
	if !hasString(wl.Relations, WikiImpactWikiInternalLink) {
		t.Fatalf("wiki internal link relation missing: %+v", wl)
	}
	bl := wikiImpactItem(t, res, wikiBacklink.ID)
	if !hasString(bl.Relations, WikiImpactWikiBacklink) {
		t.Fatalf("wiki backlink relation missing: %+v", bl)
	}

	// ACL isolation and feedback-edge exclusion / domain-only exclusion.
	for _, absent := range []string{otherACL.ID, otherProjectSameDomain.ID} {
		for _, it := range res.Affected {
			if it.NodeID == absent {
				t.Fatalf("node %s must not be part of impact: %+v", absent, it)
			}
		}
	}

	// Deterministic across repeated calls (ignore GeneratedAt).
	res2, err := s.AnalyzeWikiImpact(ctx, target.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(res.Affected, res2.Affected) || !reflect.DeepEqual(res.AffectedNodeIDs, res2.AffectedNodeIDs) {
		t.Fatalf("impact analysis is not deterministic:\nfirst=%+v\nsecond=%+v", res.Affected, res2.Affected)
	}
	sorted := append([]string{}, res.AffectedNodeIDs...)
	sort.Strings(sorted)
	if !reflect.DeepEqual(sorted, res.AffectedNodeIDs) {
		t.Fatalf("affected_node_ids not sorted: %v", res.AffectedNodeIDs)
	}

	// Multi-id analysis keeps order/dedupes input.
	many, err := s.AnalyzeWikiImpacts(ctx, []string{target.ID, target.ID, linkOut.ID})
	if err != nil || len(many) != 2 {
		t.Fatalf("AnalyzeWikiImpacts = len %d err %v, want 2", len(many), err)
	}
}

func TestAnalyzeWikiImpactMissingKnowledge(t *testing.T) {
	ctx := context.Background()
	s, _, _ := testService(t)
	if _, err := s.AnalyzeWikiImpact(ctx, "k_does_not_exist"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("missing knowledge error = %v, want store.ErrNotFound", err)
	}
	if _, err := s.AnalyzeWikiImpact(ctx, "   "); err == nil {
		t.Fatal("empty knowledge id must be rejected")
	}
}

func TestAnalyzeWikiImpactEmptyACLIsStrict(t *testing.T) {
	ctx := context.Background()
	s, _, _ := testService(t)
	// Two unowned (empty-ACL) knowledge items must never be linked by impact.
	seedWikiKnowledge(t, s, domain.Knowledge{ID: "k_unowned_a", NodeID: "k_unowned_a", Title: "A", Summary: "alpha", ProjectID: "proj-u", KnowledgeDomain: "delivery", ACLPolicyID: "", Status: "active", Confidence: 0.9, SourceType: "manual"}, nil)
	seedWikiKnowledge(t, s, domain.Knowledge{ID: "k_unowned_b", NodeID: "k_unowned_b", Title: "B", Summary: "beta", ProjectID: "proj-u", KnowledgeDomain: "delivery", ACLPolicyID: "", Status: "active", Confidence: 0.9, SourceType: "manual"}, nil)
	res, err := s.AnalyzeWikiImpact(ctx, "k_unowned_a")
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Affected) != 0 {
		t.Fatalf("empty-ACL impact must stay strict, got %+v", res.Affected)
	}
}

func TestParseWikiNodeLinks(t *testing.T) {
	content := "See [[k_a]], [x](wiki:k_b), [y](/wiki/k_c#section), [z](/api/admin/wiki/k_d?x=1), [ext](https://example.com/wiki/k_e), and [[k_a|alias]]."
	got := parseWikiNodeLinks(content)
	want := []string{"k_a", "k_b", "k_c", "k_d"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("parseWikiNodeLinks = %v, want %v", got, want)
	}
}
