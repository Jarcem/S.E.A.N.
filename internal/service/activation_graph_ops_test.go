package service

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strconv"
	"testing"
	"time"

	"github.com/Jarcem/S.E.A.N/internal/domain"
)

func seedGraphKnowledge(t *testing.T, s *Service, id, aclID, sourceDocID, status string, pages []int, content string) {
	t.Helper()
	now := domain.Now()
	k := domain.Knowledge{
		ID: id, NodeID: id, Title: "Title " + id, Summary: content,
		ProjectID: "proj", KnowledgeDomain: "general", ACLPolicyID: aclID,
		Status: status, Confidence: 0.9, SourceType: "rag", SourceDocumentID: sourceDocID,
		Version: 1, CreatedAt: now, UpdatedAt: now,
	}
	if pages == nil {
		pages = []int{0}
	}
	chunks := make([]domain.KnowledgeChunk, 0, len(pages))
	for i, p := range pages {
		chunks = append(chunks, domain.KnowledgeChunk{
			ID: id + "_chunk" + strconv.Itoa(i), KnowledgeID: id, ChunkIndex: i,
			Content: content, ContentHash: fmt.Sprintf("hash-%s-%d", id, i),
			ACLPolicyID: aclID, PageNo: p, SourceDocID: sourceDocID,
		})
	}
	if err := s.St.SaveKnowledgeBundle(context.Background(), k, chunks, nil, "graph-test"); err != nil {
		t.Fatalf("seed knowledge %s: %v", id, err)
	}
}

func explicitEdgesFor(t *testing.T, s *Service, nodeID string) []domain.ActivationEdge {
	t.Helper()
	edges, err := s.St.ListActivationEdges(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	out := []domain.ActivationEdge{}
	for _, e := range edges {
		if e.EdgeType == "explicit_link" && e.SrcID == nodeID {
			out = append(out, e)
		}
	}
	return out
}

func TestStructureEdgesSameDocumentCapDeterministicIdempotent(t *testing.T) {
	ctx := context.Background()
	s, st, acl := testService(t)
	ids := []string{"k00", "k01", "k02", "k03", "k04", "k05", "k06", "k07", "k08", "k09"}
	for _, id := range ids {
		seedGraphKnowledge(t, s, id, acl, "src_doc_1", "active", nil, "same document content")
	}
	k, err := st.GetKnowledge(ctx, "k00")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.connectStructureEdges(ctx, k); err != nil {
		t.Fatal(err)
	}
	edges, err := st.ListActivationEdges(ctx)
	if err != nil {
		t.Fatal(err)
	}
	structure := map[string]float64{}
	byPair := map[string]domain.ActivationEdge{}
	for _, e := range edges {
		if e.Source != "structure" {
			continue
		}
		if e.EdgeType != "explicit_link" {
			t.Fatalf("structure edge type = %q, want explicit_link", e.EdgeType)
		}
		if math.Abs(e.Weight-0.9) > 1e-9 {
			t.Fatalf("same-document structure weight = %v, want 0.9", e.Weight)
		}
		structure[e.SrcID+"->"+e.DstID] = e.Weight
		byPair[e.SrcID+"->"+e.DstID] = e
	}
	if len(structure) == 0 {
		t.Fatal("expected same-document structure edges")
	}
	// Symmetric, capped at 8 per node, and all 10 members are present.
	degree := map[string]int{}
	for _, id := range ids {
		degree[id] = 0
	}
	for key := range structure {
		parts := splitArrow(key)
		if _, ok := structure[parts[1]+"->"+parts[0]]; !ok {
			t.Fatalf("structure edge %s missing reverse direction", key)
		}
		degree[parts[0]]++
	}
	for id, deg := range degree {
		if deg > structureEdgeCap {
			t.Fatalf("node %s structure degree = %d, want <= %d", id, deg, structureEdgeCap)
		}
	}
	// Greedy by (weight desc, ids asc) fills k00..k08 to 8 neighbours each;
	// the highest id k09 loses every tie-break (deterministic truncation).
	if degree["k00"] != 8 || degree["k09"] != 0 {
		t.Fatalf("unexpected structure degrees: k00=%d k09=%d all=%v", degree["k00"], degree["k09"], degree)
	}
	if len(structure) != 72 { // 36 undirected pairs * 2 directions
		t.Fatalf("structure edge rows = %d, want 72", len(structure))
	}
	if _, ok := structure["k00->k09"]; ok {
		t.Fatal("k00->k09 should have been truncated by the per-node cap")
	}

	// Idempotent: a second run writes nothing and does not add audits.
	auditBefore := len(auditsWithAction(t, s, "activation_structure_edge_added"))
	if err := s.connectStructureEdges(ctx, k); err != nil {
		t.Fatal(err)
	}
	edges2, err := st.ListActivationEdges(ctx)
	if err != nil {
		t.Fatal(err)
	}
	structure2 := map[string]float64{}
	for _, e := range edges2 {
		if e.Source == "structure" {
			structure2[e.SrcID+"->"+e.DstID] = e.Weight
		}
	}
	if len(structure2) != len(structure) {
		t.Fatalf("second run changed structure edge count: %d -> %d", len(structure), len(structure2))
	}
	for k, v := range structure {
		if structure2[k] != v {
			t.Fatalf("second run changed structure edge %s: %v -> %v", k, v, structure2[k])
		}
	}
	if auditAfter := len(auditsWithAction(t, s, "activation_structure_edge_added")); auditAfter != auditBefore {
		t.Fatalf("idempotent structure rerun added audits: %d -> %d", auditBefore, auditAfter)
	}

	// Deterministic across a fresh service with the same member set: the
	// selected edge set is identical.
	s2, st2, acl2 := testService(t)
	for _, id := range []string{"k09", "k08", "k07", "k06", "k05", "k04", "k03", "k02", "k01", "k00"} {
		seedGraphKnowledge(t, s2, id, acl2, "src_doc_1", "active", nil, "same document content")
	}
	k2, err := st2.GetKnowledge(ctx, "k00")
	if err != nil {
		t.Fatal(err)
	}
	if err := s2.connectStructureEdges(ctx, k2); err != nil {
		t.Fatal(err)
	}
	edgesAlt, err := st2.ListActivationEdges(ctx)
	if err != nil {
		t.Fatal(err)
	}
	alt := map[string]float64{}
	for _, e := range edgesAlt {
		if e.Source == "structure" {
			alt[e.SrcID+"->"+e.DstID] = e.Weight
		}
	}
	if len(alt) != len(structure) {
		t.Fatalf("non-deterministic structure edge count: %d vs %d", len(structure), len(alt))
	}
	for key := range structure {
		if _, ok := alt[key]; !ok {
			t.Fatalf("non-deterministic structure edge: %s missing on fresh service", key)
		}
	}
}

func splitArrow(key string) [2]string {
	for i := 0; i+1 < len(key); i++ {
		if key[i] == '-' && key[i+1] == '>' {
			return [2]string{key[:i], key[i+2:]}
		}
	}
	return [2]string{key, ""}
}

func TestStructureEdgesAdjacentPagesAndNoFullClique(t *testing.T) {
	ctx := context.Background()
	s, st, acl := testService(t)
	// a: pages 1-2, b: pages 3-4, c: pages 5-6.
	// a-b and b-c are adjacent -> 0.6; a-c are not adjacent -> no edge.
	seedGraphKnowledge(t, s, "a", acl, "doc-pages", "active", []int{1, 2}, "a")
	seedGraphKnowledge(t, s, "b", acl, "doc-pages", "active", []int{3, 4}, "b")
	seedGraphKnowledge(t, s, "c", acl, "doc-pages", "active", []int{5, 6}, "c")
	k, err := st.GetKnowledge(ctx, "a")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.connectStructureEdges(ctx, k); err != nil {
		t.Fatal(err)
	}
	edges, err := st.ListActivationEdges(ctx)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]float64{}
	for _, e := range edges {
		if e.Source == "structure" {
			got[e.SrcID+"->"+e.DstID] = e.Weight
		}
	}
	if len(got) != 4 {
		t.Fatalf("structure edges = %v, want a<->b and b<->c only", got)
	}
	for _, key := range []string{"a->b", "b->a", "b->c", "c->b"} {
		if math.Abs(got[key]-0.6) > 1e-9 {
			t.Fatalf("adjacent-page edge %s weight = %v, want 0.6", key, got[key])
		}
	}
	if _, ok := got["a->c"]; ok {
		t.Fatal("non-adjacent same-document knowledge must not be connected")
	}
	if _, ok := got["a->a"]; ok {
		t.Fatal("self edge created")
	}

	// Overlapping/parent blocks get 0.9.
	s2, st2, acl2 := testService(t)
	seedGraphKnowledge(t, s2, "p", acl2, "doc-parent", "active", []int{1, 2, 3}, "p")
	seedGraphKnowledge(t, s2, "q", acl2, "doc-parent", "active", []int{2}, "q")
	kp, err := st2.GetKnowledge(ctx, "p")
	if err != nil {
		t.Fatal(err)
	}
	if err := s2.connectStructureEdges(ctx, kp); err != nil {
		t.Fatal(err)
	}
	edges2, err := st2.ListActivationEdges(ctx)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, e := range edges2 {
		if e.Source == "structure" && e.SrcID == "p" && e.DstID == "q" {
			found = true
			if math.Abs(e.Weight-0.9) > 1e-9 {
				t.Fatalf("overlapping-page edge weight = %v, want 0.9", e.Weight)
			}
		}
	}
	if !found {
		t.Fatal("overlapping-page structure edge missing")
	}
}

func TestStructureEdgesACLIsolationAndPreserveExistingLinks(t *testing.T) {
	ctx := context.Background()
	s, st, aclA := testService(t)
	aclB, err := st.CreateACL(ctx, "graph-acl-b", "second acl")
	if err != nil {
		t.Fatal(err)
	}
	seedGraphKnowledge(t, s, "a1", aclA, "doc-acl", "active", []int{1}, "a")
	seedGraphKnowledge(t, s, "a2", aclA, "doc-acl", "active", []int{2}, "a")
	seedGraphKnowledge(t, s, "a3", aclA, "doc-acl", "active", []int{1, 2}, "a")
	seedGraphKnowledge(t, s, "b1", aclB.ID, "doc-acl", "active", []int{1}, "b")
	// a1 and a2 already have a similarity link; structure must not overwrite it.
	ts := domain.Now()
	for _, dir := range [][2]string{{"a1", "a2"}, {"a2", "a1"}} {
		if err := st.UpsertActivationEdge(ctx, domain.ActivationEdge{SrcID: dir[0], DstID: dir[1], EdgeType: "explicit_link", Weight: 0.8, Source: "similarity", UpdatedAt: ts}); err != nil {
			t.Fatal(err)
		}
	}
	k, err := st.GetKnowledge(ctx, "a1")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.connectStructureEdges(ctx, k); err != nil {
		t.Fatal(err)
	}
	edges, err := st.ListActivationEdges(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range edges {
		if e.SrcID == "b1" || e.DstID == "b1" {
			t.Fatalf("cross-ACL structure edge created: %+v", e)
		}
	}
	// a1<->a2 remains similarity 0.8 (not structure 0.9), while a1<->a3 and
	// a2<->a3 become structure 0.9.
	foundA1A2 := false
	foundStructure := 0
	for _, e := range edges {
		if e.EdgeType != "explicit_link" {
			continue
		}
		if (e.SrcID == "a1" && e.DstID == "a2") || (e.SrcID == "a2" && e.DstID == "a1") {
			if e.Source == "structure" {
				t.Fatalf("structure overwrote existing similarity link: %+v", e)
			}
			if e.Source == "similarity" && e.Weight == 0.8 {
				foundA1A2 = true
			}
		}
		if e.Source == "structure" {
			foundStructure++
		}
	}
	if !foundA1A2 {
		t.Fatal("existing similarity link a1<->a2 was lost")
	}
	if foundStructure != 4 { // a1<->a3 and a2<->a3, both directions
		t.Fatalf("structure edge rows = %d, want 4", foundStructure)
	}

	// Empty source_document_id never creates structure edges.
	seedGraphKnowledge(t, s, "e1", aclA, "", "active", nil, "e")
	seedGraphKnowledge(t, s, "e2", aclA, "", "active", nil, "e")
	ke1, err := st.GetKnowledge(ctx, "e1")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.connectStructureEdges(ctx, ke1); err != nil {
		t.Fatal(err)
	}
	for _, e := range explicitEdgesFor(t, s, "e1") {
		t.Fatalf("empty source_document_id created structure edge: %+v", e)
	}
}

func TestManualLinkCapsTieBreakSymmetryAndRemoval(t *testing.T) {
	ctx := context.Background()
	s, st, aclA := testService(t)
	aclB, err := st.CreateACL(ctx, "manual-acl-b", "second acl")
	if err != nil {
		t.Fatal(err)
	}
	seedGraphKnowledge(t, s, "src", aclA, "", "active", nil, "source")
	for i := 1; i <= 10; i++ {
		seedGraphKnowledge(t, s, fmt.Sprintf("m%02d", i), aclA, "", "active", nil, "target")
	}
	seedGraphKnowledge(t, s, "m11", aclA, "", "active", nil, "target")
	seedGraphKnowledge(t, s, "a_small", aclA, "", "active", nil, "small id target")
	seedGraphKnowledge(t, s, "other_acl", aclB.ID, "", "active", nil, "other acl")

	// Cross-ACL and self links are rejected.
	if _, err := s.AddManualLink(ctx, "src", "other_acl", "related", "admin"); !errors.Is(err, ErrManualLinkCrossACL) {
		t.Fatalf("cross-ACL error = %v, want ErrManualLinkCrossACL", err)
	}
	if _, err := s.AddManualLink(ctx, "src", "src", "related", "admin"); !errors.Is(err, ErrManualLinkSelf) {
		t.Fatalf("self link error = %v, want ErrManualLinkSelf", err)
	}
	if len(explicitEdgesFor(t, s, "src")) != 0 {
		t.Fatal("rejected links must not create edges")
	}

	// Fill the per-node manual cap (10).
	for i := 1; i <= 10; i++ {
		res, err := s.AddManualLink(ctx, "src", fmt.Sprintf("m%02d", i), "related", "admin")
		if err != nil {
			t.Fatalf("add manual link m%02d: %v", i, err)
		}
		if !res.Created || res.Source != "manual" || res.Weight != 0.8 {
			t.Fatalf("manual link result = %+v", res)
		}
	}
	if got := len(explicitEdgesFor(t, s, "src")); got != 10 {
		t.Fatalf("outgoing explicit rows after 10 manual links = %d, want 10", got)
	}

	// 11th link whose target id sorts after the current neighbours is
	// rejected by the stable-id tie-break, with no mutation.
	if _, err := s.AddManualLink(ctx, "src", "m11", "too many", "admin"); !errors.Is(err, ErrManualLinkCapExceeded) {
		t.Fatalf("over-cap error = %v, want ErrManualLinkCapExceeded", err)
	}
	if got := len(explicitEdgesFor(t, s, "src")); got != 10 {
		t.Fatalf("rejected over-cap link mutated graph: rows=%d", got)
	}
	// A new link with a smaller stable id displaces the largest-id manual
	// neighbour (m10) and succeeds.
	res, err := s.AddManualLink(ctx, "src", "a_small", "displace", "admin")
	if err != nil {
		t.Fatalf("add smaller-id manual link: %v", err)
	}
	if !res.Created {
		t.Fatalf("expected created=true, got %+v", res)
	}
	out := explicitEdgesFor(t, s, "src")
	if len(out) != 10 {
		t.Fatalf("outgoing explicit rows after displacement = %d, want 10", len(out))
	}
	hasSmall, hasM10 := false, false
	for _, e := range out {
		if e.DstID == "a_small" {
			hasSmall = true
		}
		if e.DstID == "m10" {
			hasM10 = true
		}
	}
	if !hasSmall || hasM10 {
		t.Fatalf("stable-id tie-break failed: has_small=%v has_m10=%v", hasSmall, hasM10)
	}
	// Symmetry: the displaced peer's reverse edge is also gone.
	for _, e := range explicitEdgesFor(t, s, "m10") {
		if e.DstID == "src" {
			t.Fatalf("displaced manual link left reverse edge: %+v", e)
		}
	}
	// Manual links are symmetric in both directions.
	for _, e := range explicitEdgesFor(t, s, "src") {
		revFound := false
		for _, rev := range explicitEdgesFor(t, s, e.DstID) {
			if rev.DstID == "src" && rev.Source == "manual" && rev.Weight == e.Weight {
				revFound = true
			}
		}
		if !revFound {
			t.Fatalf("manual link %s->%s missing reverse", e.SrcID, e.DstID)
		}
	}
	if n := len(auditsWithAction(t, s, "activation_manual_link_added")); n != 11 {
		t.Fatalf("manual link add audits = %d, want 11", n)
	}

	// Idempotent repeat of an existing manual link returns created=false.
	res, err = s.AddManualLink(ctx, "src", "m01", "again", "admin")
	if err != nil || res.Created || res.Source != "manual" {
		t.Fatalf("repeat manual link = %+v, %v", res, err)
	}

	// Removal deletes both directions, audits, and is idempotent.
	deleted, err := s.RemoveManualLink(ctx, "src", "m01", "admin")
	if err != nil || !deleted {
		t.Fatalf("remove manual link = %v, %v", deleted, err)
	}
	for _, e := range explicitEdgesFor(t, s, "src") {
		if e.DstID == "m01" {
			t.Fatalf("manual edge src->m01 survived removal: %+v", e)
		}
	}
	for _, e := range explicitEdgesFor(t, s, "m01") {
		if e.DstID == "src" {
			t.Fatalf("reverse manual edge m01->src survived removal: %+v", e)
		}
	}
	if n := len(auditsWithAction(t, s, "activation_manual_link_removed")); n != 1 {
		t.Fatalf("manual link remove audits = %d, want 1", n)
	}
	deleted, err = s.RemoveManualLink(ctx, "src", "m01", "admin")
	if err != nil || deleted {
		t.Fatalf("second removal = %v, %v, want false,nil", deleted, err)
	}
	if n := len(auditsWithAction(t, s, "activation_manual_link_removed")); n != 1 {
		t.Fatalf("idempotent removal added audits: %d", n)
	}

	// Listing links reports manual links.
	links, err := s.ListKnowledgeLinks(ctx, "src")
	if err != nil {
		t.Fatal(err)
	}
	if len(links) != 9 { // a_small + m02..m09
		t.Fatalf("links = %+v, want 9", links)
	}
	for _, l := range links {
		if !l.Manual || l.Source != "manual" || l.Weight != 0.8 {
			t.Fatalf("unexpected link entry: %+v", l)
		}
	}
}

func TestManualLinkTotalExplicitNeighborCap(t *testing.T) {
	ctx := context.Background()
	s, st, acl := testService(t)
	seedGraphKnowledge(t, s, "cap_src", acl, "", "active", nil, "cap source")
	seedGraphKnowledge(t, s, "aa_new", acl, "", "active", nil, "new manual target")
	for i := 1; i <= 8; i++ {
		seedGraphKnowledge(t, s, fmt.Sprintf("s%02d", i), acl, "", "active", nil, "structure")
	}
	for i := 1; i <= 3; i++ {
		seedGraphKnowledge(t, s, fmt.Sprintf("sim%02d", i), acl, "", "active", nil, "similarity")
	}
	for i := 1; i <= 9; i++ {
		seedGraphKnowledge(t, s, fmt.Sprintf("man%02d", i), acl, "", "active", nil, "manual")
	}
	ts := domain.Now()
	add := func(dst, source string, weight float64) {
		t.Helper()
		for _, dir := range [][2]string{{"cap_src", dst}, {dst, "cap_src"}} {
			if err := st.UpsertActivationEdge(ctx, domain.ActivationEdge{SrcID: dir[0], DstID: dir[1], EdgeType: "explicit_link", Weight: weight, Source: source, UpdatedAt: ts}); err != nil {
				t.Fatal(err)
			}
		}
	}
	for i := 1; i <= 8; i++ {
		add(fmt.Sprintf("s%02d", i), "structure", 0.9)
	}
	for i := 1; i <= 3; i++ {
		add(fmt.Sprintf("sim%02d", i), "similarity", 0.8)
	}
	for i := 1; i <= 9; i++ {
		add(fmt.Sprintf("man%02d", i), "manual", 0.8)
	}
	if got := len(explicitEdgesFor(t, s, "cap_src")); got != 20 {
		t.Fatalf("precondition explicit rows = %d, want 20", got)
	}
	// Adding a 10th manual link to the node (total would be 21) succeeds only
	// because aa_new sorts before the other weight-0.8 neighbours; the two
	// highest-id similarity neighbours are pruned instead. Highest weight is
	// preserved (all 8 structure edges stay).
	res, err := s.AddManualLink(ctx, "cap_src", "aa_new", "cap test", "admin")
	if err != nil {
		t.Fatalf("add manual link at total cap: %v", err)
	}
	if !res.Created {
		t.Fatalf("expected created link, got %+v", res)
	}
	out := explicitEdgesFor(t, s, "cap_src")
	if len(out) != 20 {
		t.Fatalf("explicit rows after total-cap reconcile = %d, want 20", len(out))
	}
	sourceCounts := map[string]int{}
	for _, e := range out {
		sourceCounts[e.Source]++
	}
	if sourceCounts["structure"] != 8 {
		t.Fatalf("highest-weight structure links were not preserved: %v", sourceCounts)
	}
	if sourceCounts["manual"] != 10 {
		t.Fatalf("manual count = %d, want 10", sourceCounts["manual"])
	}
	if sourceCounts["similarity"] != 2 { // sim03 (largest stable id) is pruned
		t.Fatalf("similarity count = %d, want 2: %v", sourceCounts["similarity"], sourceCounts)
	}
	hasNew := false
	for _, e := range out {
		if e.DstID == "aa_new" {
			hasNew = true
		}
	}
	if !hasNew {
		t.Fatal("new manual link missing after total-cap reconcile")
	}

	// Now add a link whose target id sorts after every weight-0.8 neighbour
	// (zz_late) while total is already 20, but manual is already 10: it is
	// rejected by the manual cap without mutation.
	seedGraphKnowledge(t, s, "zz_late", acl, "", "active", nil, "late target")
	if _, err := s.AddManualLink(ctx, "cap_src", "zz_late", "late", "admin"); !errors.Is(err, ErrManualLinkCapExceeded) {
		t.Fatalf("late target error = %v, want ErrManualLinkCapExceeded", err)
	}
	if got := len(explicitEdgesFor(t, s, "cap_src")); got != 20 {
		t.Fatalf("rejected late link mutated graph: rows=%d", got)
	}
}

func TestManualLinkPreservesNonManualExplicitLink(t *testing.T) {
	ctx := context.Background()
	s, st, acl := testService(t)
	seedGraphKnowledge(t, s, "k1", acl, "doc", "active", nil, "one")
	seedGraphKnowledge(t, s, "k2", acl, "doc", "active", nil, "two")
	ts := domain.Now()
	for _, dir := range [][2]string{{"k1", "k2"}, {"k2", "k1"}} {
		if err := st.UpsertActivationEdge(ctx, domain.ActivationEdge{SrcID: dir[0], DstID: dir[1], EdgeType: "explicit_link", Weight: 0.9, Source: "structure", UpdatedAt: ts}); err != nil {
			t.Fatal(err)
		}
	}
	res, err := s.AddManualLink(ctx, "k1", "k2", "already linked", "admin")
	if err != nil {
		t.Fatal(err)
	}
	if res.Created || res.Source != "structure" || res.Weight != 0.9 {
		t.Fatalf("existing link result = %+v", res)
	}
	// Removing the manual link must not remove the structure link.
	deleted, err := s.RemoveManualLink(ctx, "k1", "k2", "admin")
	if err != nil || deleted {
		t.Fatalf("remove non-manual link = %v, %v; want false,nil", deleted, err)
	}
	if got := len(explicitEdgesFor(t, s, "k1")); got != 1 {
		t.Fatalf("non-manual explicit link affected by manual removal: %d", got)
	}
}

func TestActivationGraphHealthReportAndABPrecheck(t *testing.T) {
	ctx := context.Background()
	s, st, acl := testService(t)
	seedGraphKnowledge(t, s, "k1", acl, "", "active", nil, "one")
	seedGraphKnowledge(t, s, "k2", acl, "", "active", nil, "two")
	seedGraphKnowledge(t, s, "k3", acl, "", "active", nil, "three")

	// Empty graph: all knowledge isolated, no exposure data -> null rate, not ready.
	h, err := s.ActivationGraphHealth(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if h.KnowledgeNodes != 3 || h.IsolatedKnowledgeCount != 3 || len(h.IsolatedKnowledge) != 3 {
		t.Fatalf("empty graph nodes/isolated = %d/%d %v", h.KnowledgeNodes, h.IsolatedKnowledgeCount, h.IsolatedKnowledge)
	}
	if h.EdgeCounts.Total != 0 || h.FeedbackEdgeCount != 0 || h.FeedbackEdgeShare != 0 {
		t.Fatalf("empty graph edge counts = %+v fb=%d share=%v", h.EdgeCounts, h.FeedbackEdgeCount, h.FeedbackEdgeShare)
	}
	if h.DegreeDistribution["0"] != 3 || h.Degree.Max != 0 {
		t.Fatalf("empty graph degree = %+v stats=%+v", h.DegreeDistribution, h.Degree)
	}
	if h.ExplicitNeighborCapViolations != 0 || h.ExplicitSourceCapViolations != 0 {
		t.Fatalf("empty graph cap violations: %+v", h)
	}
	if h.ABPrecheck.ActivationOnlyExposureRate != nil {
		t.Fatalf("exposure rate without data = %v, want nil", *h.ABPrecheck.ActivationOnlyExposureRate)
	}
	if h.ABPrecheck.ActivationOnlyEligibleSearches != 0 || h.Ready || h.ABPrecheck.Ready {
		t.Fatalf("empty graph should not be A/B ready: precheck=%+v ready=%v", h.ABPrecheck, h.Ready)
	}
	if len(h.Warnings) == 0 || h.Warning == "" {
		t.Fatal("empty graph should emit warnings")
	}
	if h.FeedbackLearning.Enabled {
		t.Fatal("feedback learning should report disabled by default")
	}

	// Build edges: explicit k1<->k2 (0.9), implicit k1<->k2 (0.5),
	// feedback k2<->k3 (0.3, via learning).
	ts := domain.Now()
	for _, e := range []domain.ActivationEdge{
		{SrcID: "k1", DstID: "k2", EdgeType: "explicit_link", Weight: 0.9, Source: "structure", UpdatedAt: ts},
		{SrcID: "k2", DstID: "k1", EdgeType: "explicit_link", Weight: 0.9, Source: "structure", UpdatedAt: ts},
		{SrcID: "k1", DstID: "k2", EdgeType: "implicit_cooccur", Weight: 0.5, Source: "hebbian", UpdatedAt: ts},
		{SrcID: "k2", DstID: "k1", EdgeType: "implicit_cooccur", Weight: 0.5, Source: "hebbian", UpdatedAt: ts},
	} {
		if err := st.UpsertActivationEdge(ctx, e); err != nil {
			t.Fatal(err)
		}
	}
	enableFeedbackLearning(t, s, nil)
	insertFeedbackSearch(t, s, "srch_health", "sess-health", TaskOutcomeSuccess, time.Now().UTC().Add(-time.Minute), map[string]string{"k2": "adopted", "k3": "adopted"})
	if _, err := s.RunFeedbackLearning(ctx); err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertActivationNode(ctx, "k1", "knowledge"); err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertActivationNode(ctx, "k2", "knowledge"); err != nil {
		t.Fatal(err)
	}

	h, err = s.ActivationGraphHealth(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if h.ActivationNodes != 2 || h.KnowledgeNodes != 3 {
		t.Fatalf("node counts: knowledge=%d activation=%d", h.KnowledgeNodes, h.ActivationNodes)
	}
	if h.EdgeCounts.Total != 6 {
		t.Fatalf("edge total = %d, want 6: %+v", h.EdgeCounts.Total, h.EdgeCounts)
	}
	if h.EdgeCountsByType["explicit_link"] != 2 || h.EdgeCountsByType["implicit_cooccur"] != 2 || h.EdgeCountsByType["feedback_cooccur"] != 2 {
		t.Fatalf("edge counts by type = %v", h.EdgeCountsByType)
	}
	if h.EdgeCountsBySource["structure"] != 2 || h.EdgeCountsBySource["hebbian"] != 2 || h.EdgeCountsBySource["feedback"] != 2 {
		t.Fatalf("edge counts by source = %v", h.EdgeCountsBySource)
	}
	if h.FeedbackEdgeCount != 2 || h.FeedbackEdgeRows != 2 || h.FeedbackPairCount != 1 {
		t.Fatalf("feedback counts = count %d rows %d pairs %d", h.FeedbackEdgeCount, h.FeedbackEdgeRows, h.FeedbackPairCount)
	}
	if math.Abs(h.FeedbackEdgeShare-2.0/6.0) > 1e-9 {
		t.Fatalf("feedback share = %v, want 1/3", h.FeedbackEdgeShare)
	}
	if h.IsolatedKnowledgeCount != 0 || h.DegreeDistribution["1"] != 2 || h.DegreeDistribution["2"] != 1 {
		t.Fatalf("degree/isolated = %v isolated=%d", h.DegreeDistribution, h.IsolatedKnowledgeCount)
	}
	if h.Degree.Max != 2 || math.Abs(h.Degree.Average-4.0/3.0) > 1e-9 {
		t.Fatalf("degree stats = %+v", h.Degree)
	}
	// edge_scale default 0.4: explicit 0.9 and implicit 0.5 propagate; feedback 0.3 does not.
	if h.PropagatableKnowledgeCount != 2 || h.KnowledgeWithoutPropagatableEdgeCount != 1 {
		t.Fatalf("propagatable = %d/%d", h.PropagatableKnowledgeCount, h.KnowledgeWithoutPropagatableEdgeCount)
	}
	if h.ExplicitNeighborCapViolations != 0 || h.ExplicitSourceCapViolations != 0 {
		t.Fatalf("cap violations = %d/%d", h.ExplicitNeighborCapViolations, h.ExplicitSourceCapViolations)
	}

	// One eligible search with zero activation-only items => exposure rate 0
	// (not null), not ready; adding an exposed search reaches 0.5 and ready.
	now := time.Now().UTC()
	expose := func(id string, ao int) {
		t.Helper()
		if err := st.InsertSearchEvent(ctx, domain.SearchEvent{ID: id, SessionID: "sess-exposure", APIKeyID: "key", ActivationEnabled: true, ResultCount: 2, ActivationOnlyCount: ao, Results: `[{"knowledge_id":"k1"},{"knowledge_id":"k2"}]`, CreatedAt: now.Format(time.RFC3339Nano)}); err != nil {
			t.Fatal(err)
		}
	}
	expose("srch_expose_0", 0)
	h, err = s.ActivationGraphHealth(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if h.ABPrecheck.ActivationOnlyExposureRate == nil || math.Abs(*h.ABPrecheck.ActivationOnlyExposureRate-0) > 1e-9 {
		t.Fatalf("exposure rate with no exposure = %v, want 0", h.ABPrecheck.ActivationOnlyExposureRate)
	}
	if h.Ready {
		t.Fatal("ready should be false when exposure rate is 0")
	}
	expose("srch_expose_1", 1)
	expose("srch_expose_2", 1)
	h, err = s.ActivationGraphHealth(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if h.ABPrecheck.ActivationOnlyExposedSearches != 2 || h.ABPrecheck.ActivationOnlyEligibleSearches != 4 {
		t.Fatalf("exposure counts = %d/%d, want 2/4 (srch_health + expose_0 are unexposed)", h.ABPrecheck.ActivationOnlyExposedSearches, h.ABPrecheck.ActivationOnlyEligibleSearches)
	}
	if h.ABPrecheck.ActivationOnlyExposureRate == nil || math.Abs(*h.ABPrecheck.ActivationOnlyExposureRate-0.5) > 1e-9 {
		t.Fatalf("exposure rate = %v, want 0.5", h.ABPrecheck.ActivationOnlyExposureRate)
	}
	if !h.ABPrecheck.Ready || !h.Ready {
		t.Fatalf("precheck should be ready at exposure 0.5: %+v warnings=%v", h.ABPrecheck, h.Warnings)
	}
}

func TestActivationGraphHealthReportsCapViolations(t *testing.T) {
	ctx := context.Background()
	s, st, acl := testService(t)
	seedGraphKnowledge(t, s, "heavy", acl, "", "active", nil, "heavy")
	ts := domain.Now()
	for i := 0; i < 21; i++ {
		other := fmt.Sprintf("n%02d", i)
		seedGraphKnowledge(t, s, other, acl, "", "active", nil, "neighbor")
		if err := st.UpsertActivationEdge(ctx, domain.ActivationEdge{SrcID: "heavy", DstID: other, EdgeType: "explicit_link", Weight: 0.8, Source: "similarity", UpdatedAt: ts}); err != nil {
			t.Fatal(err)
		}
	}
	h, err := s.ActivationGraphHealth(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if h.ExplicitNeighborCapViolations != 1 {
		t.Fatalf("total cap violations = %d, want 1", h.ExplicitNeighborCapViolations)
	}
	if len(h.ExplicitNeighborCapViolationNodes) != 1 || h.ExplicitNeighborCapViolationNodes[0].KnowledgeID != "heavy" || h.ExplicitNeighborCapViolationNodes[0].ExplicitNeighbors != 21 {
		t.Fatalf("violation nodes = %+v", h.ExplicitNeighborCapViolationNodes)
	}
	if h.ExplicitSourceCapViolations != 1 {
		t.Fatalf("source cap violations = %d, want 1", h.ExplicitSourceCapViolations)
	}
	if h.Ready {
		t.Fatal("cap violations must block A/B ready")
	}
}

func TestPruneLegacyExplicitLinkCapsDeterministicIdempotent(t *testing.T) {
	ctx := context.Background()
	s, st, acl := testService(t)
	ts := domain.Now()
	const otherACL = "acl-other-legacy"

	// hub_total: 21 explicit edges from one node with a legacy source (no
	// per-source cap) -> total neighbour cap 20 prunes exactly the highest
	// neighbour id (n20) with equal weights.
	seedGraphKnowledge(t, s, "hub_total", acl, "", "active", nil, "hub total")
	for i := 0; i < 21; i++ {
		id := fmt.Sprintf("n%02d", i)
		seedGraphKnowledge(t, s, id, acl, "", "active", nil, "neighbor")
		if err := st.UpsertActivationEdge(ctx, domain.ActivationEdge{SrcID: "hub_total", DstID: id, EdgeType: "explicit_link", Weight: 0.8, Source: "legacy", UpdatedAt: ts}); err != nil {
			t.Fatal(err)
		}
	}
	// hub_source: 4 similarity explicit edges -> similarity source cap 3 prunes s03.
	seedGraphKnowledge(t, s, "hub_source", acl, "", "active", nil, "hub source")
	for i := 0; i < 4; i++ {
		id := fmt.Sprintf("s%02d", i)
		seedGraphKnowledge(t, s, id, acl, "", "active", nil, "similarity neighbor")
		if err := st.UpsertActivationEdge(ctx, domain.ActivationEdge{SrcID: "hub_source", DstID: id, EdgeType: "explicit_link", Weight: 0.8, Source: "similarity", UpdatedAt: ts}); err != nil {
			t.Fatal(err)
		}
	}
	// within: two explicit edges within every cap -> untouched.
	seedGraphKnowledge(t, s, "within_hub", acl, "", "active", nil, "within")
	for i := 0; i < 2; i++ {
		id := fmt.Sprintf("w%02d", i)
		seedGraphKnowledge(t, s, id, acl, "", "active", nil, "within neighbor")
		if err := st.UpsertActivationEdge(ctx, domain.ActivationEdge{SrcID: "within_hub", DstID: id, EdgeType: "explicit_link", Weight: 0.8, Source: "similarity", UpdatedAt: ts}); err != nil {
			t.Fatal(err)
		}
	}
	// Other ACL hub: global prune still repairs over-cap legacy edges, but
	// knowledge rows keep their ACL ownership.
	seedGraphKnowledge(t, s, "acl_other_hub", otherACL, "", "active", nil, "other acl hub")
	for i := 0; i < 21; i++ {
		id := fmt.Sprintf("o%02d", i)
		seedGraphKnowledge(t, s, id, otherACL, "", "active", nil, "other acl neighbor")
		if err := st.UpsertActivationEdge(ctx, domain.ActivationEdge{SrcID: "acl_other_hub", DstID: id, EdgeType: "explicit_link", Weight: 0.8, Source: "legacy", UpdatedAt: ts}); err != nil {
			t.Fatal(err)
		}
	}
	// Non-explicit edge types must be untouched even when attached to nodes
	// whose explicit edges are pruned.
	for _, e := range []domain.ActivationEdge{
		{SrcID: "hub_total", DstID: "n20", EdgeType: "implicit_cooccur", Weight: 0.5, Source: "hebbian", UpdatedAt: ts},
		{SrcID: "n20", DstID: "hub_total", EdgeType: "implicit_cooccur", Weight: 0.5, Source: "hebbian", UpdatedAt: ts},
		{SrcID: "hub_total", DstID: "n19", EdgeType: "feedback_cooccur", Weight: 0.4, Source: "feedback", UpdatedAt: ts},
	} {
		if err := st.UpsertActivationEdge(ctx, e); err != nil {
			t.Fatal(err)
		}
	}

	beforeKnowledge, err := st.ListAllKnowledge(ctx)
	if err != nil {
		t.Fatal(err)
	}
	versionBefore := s.activationWeightVersion(ctx)
	if versionBefore != 0 {
		t.Fatalf("initial activation weight version = %d, want 0", versionBefore)
	}

	pruned, err := s.PruneLegacyExplicitLinkCaps(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if pruned != 3 {
		t.Fatalf("pruned = %d, want 3 (hub_total n20, hub_source s03, acl_other_hub o20)", pruned)
	}
	// Deterministic removals: the largest equal-weight neighbour id of each hub.
	for _, tc := range []struct {
		hub        string
		want       int
		missingDst string
		keptDst    string
	}{
		{"hub_total", 20, "n20", "n00"},
		{"hub_source", 3, "s03", "s00"},
		{"within_hub", 2, "", "w00"},
		{"acl_other_hub", 20, "o20", "o00"},
	} {
		out := explicitEdgesFor(t, s, tc.hub)
		if len(out) != tc.want {
			t.Fatalf("%s explicit edges = %d, want %d", tc.hub, len(out), tc.want)
		}
		hasMissing, hasKept := false, false
		for _, e := range out {
			if e.DstID == tc.missingDst {
				hasMissing = true
			}
			if e.DstID == tc.keptDst {
				hasKept = true
			}
		}
		if tc.missingDst != "" && hasMissing {
			t.Fatalf("%s still contains pruned edge to %s", tc.hub, tc.missingDst)
		}
		if !hasKept {
			t.Fatalf("%s lost kept edge to %s", tc.hub, tc.keptDst)
		}
	}
	// Non-explicit edges remain exactly as seeded.
	edgesAfter, err := st.ListActivationEdges(ctx)
	if err != nil {
		t.Fatal(err)
	}
	otherTypeCounts := map[string]int{}
	for _, e := range edgesAfter {
		if e.EdgeType != "explicit_link" {
			otherTypeCounts[e.EdgeType]++
		}
	}
	if otherTypeCounts["implicit_cooccur"] != 2 || otherTypeCounts["feedback_cooccur"] != 1 {
		t.Fatalf("non-explicit edges after prune = %v, want implicit=2 feedback=1", otherTypeCounts)
	}
	// Audit rows: one activation_explicit_link_cap_pruned per deleted edge.
	audits := auditsWithAction(t, s, "activation_explicit_link_cap_pruned")
	if len(audits) != 3 {
		t.Fatalf("cap prune audits = %d, want 3", len(audits))
	}
	auditIDs := map[string]bool{}
	for _, a := range audits {
		auditIDs[a.ResourceID] = true
	}
	for _, want := range []string{"hub_total->n20", "hub_source->s03", "acl_other_hub->o20"} {
		if !auditIDs[want] {
			t.Fatalf("missing cap prune audit for %s: %v", want, auditIDs)
		}
	}
	// Cache invalidation advances the activation weight version.
	versionAfter := s.activationWeightVersion(ctx)
	if versionAfter <= versionBefore {
		t.Fatalf("activation weight version = %d after prune, want > %d", versionAfter, versionBefore)
	}
	// Knowledge rows and ACL ownership are untouched.
	afterKnowledge, err := st.ListAllKnowledge(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(afterKnowledge) != len(beforeKnowledge) {
		t.Fatalf("knowledge rows = %d after prune, want %d", len(afterKnowledge), len(beforeKnowledge))
	}
	otherHub, err := st.GetKnowledge(ctx, "acl_other_hub")
	if err != nil || otherHub.ACLPolicyID != otherACL {
		t.Fatalf("other ACL knowledge changed: %+v err=%v", otherHub, err)
	}

	// Idempotent: a second run deletes nothing, writes no audit and does not
	// advance the version again.
	prunedAgain, err := s.PruneLegacyExplicitLinkCaps(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if prunedAgain != 0 {
		t.Fatalf("second prune = %d, want 0", prunedAgain)
	}
	if got := len(auditsWithAction(t, s, "activation_explicit_link_cap_pruned")); got != 3 {
		t.Fatalf("audits after second prune = %d, want 3", got)
	}
	if v := s.activationWeightVersion(ctx); v != versionAfter {
		t.Fatalf("weight version changed on idempotent prune: %d -> %d", versionAfter, v)
	}
	if got := len(explicitEdgesFor(t, s, "hub_total")); got != 20 {
		t.Fatalf("hub_total explicit edges after second prune = %d, want 20", got)
	}
}

func TestRunActivationMaintenancePrunesLegacyExplicitLinkCaps(t *testing.T) {
	ctx := context.Background()
	s, st, acl := testService(t)
	ts := domain.Now()
	seedGraphKnowledge(t, s, "maint_hub", acl, "", "active", nil, "maintenance hub")
	for i := 0; i < 21; i++ {
		id := fmt.Sprintf("mn%02d", i)
		seedGraphKnowledge(t, s, id, acl, "", "active", nil, "maintenance neighbor")
		if err := st.UpsertActivationEdge(ctx, domain.ActivationEdge{SrcID: "maint_hub", DstID: id, EdgeType: "explicit_link", Weight: 0.8, Source: "legacy", UpdatedAt: ts}); err != nil {
			t.Fatal(err)
		}
	}
	// Sanity: the legacy graph is over cap before maintenance.
	health, err := s.ActivationGraphHealth(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if health.ExplicitNeighborCapViolations != 1 {
		t.Fatalf("pre-maintenance cap violations = %d, want 1", health.ExplicitNeighborCapViolations)
	}
	summary, err := s.RunActivationMaintenance(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if summary["explicit_links_pruned"] != 1 {
		t.Fatalf("maintenance summary = %v, want explicit_links_pruned=1", summary)
	}
	if got := len(explicitEdgesFor(t, s, "maint_hub")); got != 20 {
		t.Fatalf("explicit edges after maintenance = %d, want 20", got)
	}
	health, err = s.ActivationGraphHealth(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if health.ExplicitNeighborCapViolations != 0 || health.ExplicitSourceCapViolations != 0 {
		t.Fatalf("post-maintenance violations = %d/%d, want 0/0", health.ExplicitNeighborCapViolations, health.ExplicitSourceCapViolations)
	}
	summary2, err := s.RunActivationMaintenance(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if summary2["explicit_links_pruned"] != 0 {
		t.Fatalf("second maintenance prune = %d, want 0", summary2["explicit_links_pruned"])
	}
}
