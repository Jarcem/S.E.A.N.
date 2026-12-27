package service

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/Jarcem/S.E.A.N/internal/domain"
)

// SNN-V2 graph supply limits (SNN-V detail §4.2, locked by Owner 2026-12-22).
const (
	explicitNeighborCap = 20
	similarityEdgeCap   = 3
	structureEdgeCap    = 8
	manualEdgeCap       = 10
	wikiLinkEdgeCap     = 10

	structureWeightSameDoc  = 0.9
	structureWeightAdjacent = 0.6
	manualLinkWeight        = 0.8
)

// Manual link errors. Handlers map these to HTTP status codes.
var (
	ErrManualLinkSelf        = errors.New("manual link source and target must differ")
	ErrManualLinkCrossACL    = errors.New("manual links must stay within one ACL")
	ErrManualLinkCapExceeded = errors.New("manual link would exceed the explicit neighbor caps")
)

// ManualLinkResult is returned by AddManualLink.
type ManualLinkResult struct {
	SourceID string  `json:"source_id"`
	TargetID string  `json:"target_id"`
	EdgeType string  `json:"edge_type"`
	Source   string  `json:"source"`
	Weight   float64 `json:"weight"`
	Reason   string  `json:"reason,omitempty"`
	Created  bool    `json:"created"`
}

// KnowledgeLink is one outgoing explicit link of a knowledge node.
type KnowledgeLink struct {
	TargetID  string  `json:"target_id"`
	EdgeType  string  `json:"edge_type"`
	Source    string  `json:"source"`
	Weight    float64 `json:"weight"`
	UpdatedAt string  `json:"updated_at"`
	Manual    bool    `json:"manual"`
}

type orderedEdgePair struct{ Src, Dst string }

func explicitSourceCap(source string) int {
	switch source {
	case "similarity":
		return similarityEdgeCap
	case "structure":
		return structureEdgeCap
	case "manual":
		return manualEdgeCap
	case "wiki_link":
		return wikiLinkEdgeCap
	default:
		// Unknown/legacy sources are only bounded by the total explicit cap.
		return 0
	}
}

func explicitEdgeMap(edges []domain.ActivationEdge) map[orderedEdgePair]domain.ActivationEdge {
	out := make(map[orderedEdgePair]domain.ActivationEdge, len(edges))
	for _, e := range edges {
		if e.EdgeType != "explicit_link" {
			continue
		}
		out[orderedEdgePair{Src: e.SrcID, Dst: e.DstID}] = e
	}
	return out
}

func sortOrderedPairsByPriority(pairs []orderedEdgePair, edges map[orderedEdgePair]domain.ActivationEdge) {
	sort.Slice(pairs, func(i, j int) bool {
		ei, ej := edges[pairs[i]], edges[pairs[j]]
		if ei.Weight != ej.Weight {
			return ei.Weight > ej.Weight
		}
		if ei.DstID != ej.DstID {
			return ei.DstID < ej.DstID
		}
		return ei.SrcID < ej.SrcID
	})
}

// reconcileExplicitEdges enforces the locked explicit-link caps on the explicit
// edges touching scope (and every explicit neighbour of scope):
//
//   - per-source caps: similarity 3, structure 8, manual 10, wiki_link 10;
//   - per-node total explicit neighbours cap: 20.
//
// Over-limit edges are dropped lowest-priority first: lower weight is dropped
// before higher weight, and equal weights are broken by the stable neighbour id
// ascending. Removing one direction of an explicit edge also removes the
// reverse direction when present, so links stay symmetric. The function is
// pure and deterministic; callers apply the returned removals.
func reconcileExplicitEdges(candidates []domain.ActivationEdge, scope map[string]bool) (kept []domain.ActivationEdge, removed []domain.ActivationEdge) {
	explicit := explicitEdgeMap(candidates)
	if len(explicit) == 0 {
		return nil, nil
	}
	outgoing := make(map[string][]orderedEdgePair)
	for p := range explicit {
		outgoing[p.Src] = append(outgoing[p.Src], p)
	}
	for u := range outgoing {
		sortOrderedPairsByPriority(outgoing[u], explicit)
	}
	enforce := make(map[string]bool)
	for n := range scope {
		if n != "" {
			enforce[n] = true
		}
	}
	// Adding or removing an explicit link can change the degree of both
	// endpoints, so include every endpoint of an explicit edge touching scope.
	for p := range explicit {
		if scope[p.Src] || scope[p.Dst] {
			enforce[p.Src] = true
			enforce[p.Dst] = true
		}
	}
	nodes := make([]string, 0, len(enforce))
	for n := range enforce {
		nodes = append(nodes, n)
	}
	sort.Strings(nodes)

	remove := make(map[orderedEdgePair]bool)
	markRemove := func(p orderedEdgePair) {
		remove[p] = true
		rev := orderedEdgePair{Src: p.Dst, Dst: p.Src}
		if _, ok := explicit[rev]; ok {
			remove[rev] = true
		}
	}

	// Phase 1: per-source caps.
	for _, u := range nodes {
		groups := make(map[string][]orderedEdgePair)
		for _, p := range outgoing[u] {
			e := explicit[p]
			if explicitSourceCap(e.Source) > 0 {
				groups[e.Source] = append(groups[e.Source], p)
			}
		}
		sources := make([]string, 0, len(groups))
		for s := range groups {
			sources = append(sources, s)
		}
		sort.Strings(sources)
		for _, s := range sources {
			cap := explicitSourceCap(s)
			list := groups[s]
			if len(list) <= cap {
				continue
			}
			sortOrderedPairsByPriority(list, explicit)
			for _, p := range list[cap:] {
				markRemove(p)
			}
		}
	}

	// Phase 2: per-node total explicit neighbour cap, on the edges that
	// survived phase 1.
	for _, u := range nodes {
		remaining := make([]orderedEdgePair, 0, len(outgoing[u]))
		for _, p := range outgoing[u] {
			if !remove[p] {
				remaining = append(remaining, p)
			}
		}
		if len(remaining) <= explicitNeighborCap {
			continue
		}
		sortOrderedPairsByPriority(remaining, explicit)
		for _, p := range remaining[explicitNeighborCap:] {
			markRemove(p)
		}
	}

	all := make([]orderedEdgePair, 0, len(explicit))
	for p := range explicit {
		all = append(all, p)
	}
	sort.Slice(all, func(i, j int) bool {
		if all[i].Src != all[j].Src {
			return all[i].Src < all[j].Src
		}
		return all[i].Dst < all[j].Dst
	})
	kept = make([]domain.ActivationEdge, 0, len(all))
	removed = make([]domain.ActivationEdge, 0)
	for _, p := range all {
		if remove[p] {
			removed = append(removed, explicit[p])
		} else {
			kept = append(kept, explicit[p])
		}
	}
	return kept, removed
}

// reconcileExplicitNeighborCaps loads the current explicit links, enforces the
// caps for scope and its explicit neighbours, and deletes over-limit edges
// with audit. It returns the edges actually deleted.
func (s *Service) reconcileExplicitNeighborCaps(ctx context.Context, scope map[string]bool) ([]domain.ActivationEdge, error) {
	if len(scope) == 0 {
		return nil, nil
	}
	all, err := s.St.ListActivationEdges(ctx)
	if err != nil {
		return nil, err
	}
	explicit := make([]domain.ActivationEdge, 0, len(all))
	for _, e := range all {
		if e.EdgeType == "explicit_link" {
			explicit = append(explicit, e)
		}
	}
	if len(explicit) == 0 {
		return nil, nil
	}
	_, removed := reconcileExplicitEdges(explicit, scope)
	if len(removed) == 0 {
		return nil, nil
	}
	deleted := make([]domain.ActivationEdge, 0, len(removed))
	for _, e := range removed {
		ok, derr := s.St.DeleteActivationEdge(ctx, e.SrcID, e.DstID, "explicit_link")
		if derr != nil {
			return deleted, derr
		}
		if !ok {
			continue
		}
		deleted = append(deleted, e)
		_ = s.audit(ctx, "system", "activation_explicit_link_cap_pruned", "activation_edge", e.SrcID+"->"+e.DstID, "", "allow",
			fmt.Sprintf("source=%s weight=%.3f neighbor=%s cap=%d reason=explicit_neighbor_cap", e.Source, e.Weight, e.DstID, explicitNeighborCap))
	}
	if len(deleted) > 0 {
		s.invalidateActivation()
	}
	return deleted, nil
}

// PruneLegacyExplicitLinkCaps scans the whole activation graph for legacy
// explicit_link edges that exceed the locked per-source or per-node caps and
// deletes them with audit (activation_explicit_link_cap_pruned), invalidating
// the activation cache when anything is removed. It uses the same
// reconcileExplicitEdges rules as write-path reconciliation, including
// symmetric reverse-edge removal, so repeated runs are deterministic and
// idempotent. Non-explicit edge types and knowledge/ACL rows are never touched.
// It returns the number of explicit_link rows deleted.
func (s *Service) PruneLegacyExplicitLinkCaps(ctx context.Context) (int, error) {
	all, err := s.St.ListActivationEdges(ctx)
	if err != nil {
		return 0, err
	}
	scope := map[string]bool{}
	for _, e := range all {
		if e.EdgeType != "explicit_link" {
			continue
		}
		if e.SrcID != "" {
			scope[e.SrcID] = true
		}
		if e.DstID != "" {
			scope[e.DstID] = true
		}
	}
	if len(scope) == 0 {
		return 0, nil
	}
	deleted, err := s.reconcileExplicitNeighborCaps(ctx, scope)
	if err != nil {
		return len(deleted), err
	}
	return len(deleted), nil
}

type knowledgePageRange struct {
	HasPages bool
	MinPage  int
	MaxPage  int
}

func (s *Service) knowledgePageRange(ctx context.Context, knowledgeID string) knowledgePageRange {
	var r knowledgePageRange
	chunks, err := s.St.GetKnowledgeChunks(ctx, knowledgeID)
	if err != nil {
		return r
	}
	for _, c := range chunks {
		if c.PageNo <= 0 {
			continue
		}
		if !r.HasPages {
			r.HasPages = true
			r.MinPage, r.MaxPage = c.PageNo, c.PageNo
			continue
		}
		if c.PageNo < r.MinPage {
			r.MinPage = c.PageNo
		}
		if c.PageNo > r.MaxPage {
			r.MaxPage = c.PageNo
		}
	}
	return r
}

// structureEdgeWeight returns the SNN-V2 structure edge weight for two
// knowledge items sharing a source document. Parent/overlapping-block or
// same-document items without page evidence get 0.9; evidence on adjacent
// pages gets 0.6; non-adjacent page ranges are not connected (the design
// explicitly forbids full same-document clique linking).
func structureEdgeWeight(a, b knowledgePageRange) (float64, bool) {
	if !a.HasPages || !b.HasPages {
		return structureWeightSameDoc, true
	}
	if a.MinPage <= b.MaxPage && b.MinPage <= a.MaxPage {
		return structureWeightSameDoc, true
	}
	if a.MaxPage+1 == b.MinPage || b.MaxPage+1 == a.MinPage {
		return structureWeightAdjacent, true
	}
	return 0, false
}

type structureCandidate struct {
	A, B   string
	Weight float64
}

// connectStructureEdges creates/refreshes explicit_link/source=structure edges
// for knowledge items sharing the non-empty source_document_id of k within the
// same ACL. It is symmetric, deterministic (weight desc then stable id),
// capped at 8 structure neighbours per node and idempotent: stale structure
// edges for those members are removed, unchanged edges are left untouched.
// Existing similarity/manual links for a pair are never overwritten.
func (s *Service) connectStructureEdges(ctx context.Context, k domain.Knowledge) error {
	docID := strings.TrimSpace(k.SourceDocumentID)
	if docID == "" {
		return nil
	}
	all, err := s.St.ListAllKnowledge(ctx)
	if err != nil {
		return err
	}
	members := make([]domain.Knowledge, 0, 2)
	memberSet := map[string]bool{}
	for _, other := range all {
		if other.SourceDocumentID != docID || other.ACLPolicyID != k.ACLPolicyID {
			continue
		}
		if other.Status == "deleted" || other.Status == "rejected" {
			continue
		}
		members = append(members, other)
		memberSet[other.ID] = true
	}
	if len(members) == 0 {
		return nil
	}
	sort.Slice(members, func(i, j int) bool { return members[i].ID < members[j].ID })

	ranges := make(map[string]knowledgePageRange, len(members))
	for _, m := range members {
		ranges[m.ID] = s.knowledgePageRange(ctx, m.ID)
	}

	allEdges, err := s.St.ListActivationEdges(ctx)
	if err != nil {
		return err
	}
	existingStructure := map[orderedEdgePair]domain.ActivationEdge{}
	nonStructure := map[orderedEdgePair]bool{}
	structureDegree := map[string]int{}
	for _, e := range allEdges {
		if e.EdgeType != "explicit_link" {
			continue
		}
		p := orderedEdgePair{Src: e.SrcID, Dst: e.DstID}
		if e.Source == "structure" {
			existingStructure[p] = e
		} else {
			nonStructure[p] = true
		}
	}
	// Count existing structure neighbours outside the member set so the
	// per-node cap of 8 is respected globally, not just within this document.
	for p := range existingStructure {
		if memberSet[p.Src] && !memberSet[p.Dst] {
			structureDegree[p.Src]++
		}
		if memberSet[p.Dst] && !memberSet[p.Src] {
			structureDegree[p.Dst]++
		}
	}

	cands := make([]structureCandidate, 0)
	for i := 0; i < len(members); i++ {
		for j := i + 1; j < len(members); j++ {
			a, b := members[i], members[j]
			if nonStructure[orderedEdgePair{Src: a.ID, Dst: b.ID}] || nonStructure[orderedEdgePair{Src: b.ID, Dst: a.ID}] {
				continue
			}
			w, ok := structureEdgeWeight(ranges[a.ID], ranges[b.ID])
			if !ok {
				continue
			}
			cands = append(cands, structureCandidate{A: a.ID, B: b.ID, Weight: w})
		}
	}
	sort.Slice(cands, func(i, j int) bool {
		if cands[i].Weight != cands[j].Weight {
			return cands[i].Weight > cands[j].Weight
		}
		if cands[i].A != cands[j].A {
			return cands[i].A < cands[j].A
		}
		return cands[i].B < cands[j].B
	})
	deg := make(map[string]int, len(members))
	for _, m := range members {
		deg[m.ID] = structureDegree[m.ID]
	}
	desired := map[orderedEdgePair]domain.ActivationEdge{}
	ts := domain.Now()
	for _, c := range cands {
		if deg[c.A] >= structureEdgeCap || deg[c.B] >= structureEdgeCap {
			continue
		}
		deg[c.A]++
		deg[c.B]++
		for _, dir := range [][2]string{{c.A, c.B}, {c.B, c.A}} {
			desired[orderedEdgePair{Src: dir[0], Dst: dir[1]}] = domain.ActivationEdge{
				SrcID: dir[0], DstID: dir[1], EdgeType: "explicit_link", Weight: c.Weight, Source: "structure", UpdatedAt: ts,
			}
		}
	}

	changed := false
	// Upsert new/changed desired edges (sorted for deterministic audits).
	desiredPairs := make([]orderedEdgePair, 0, len(desired))
	for p := range desired {
		desiredPairs = append(desiredPairs, p)
	}
	sort.Slice(desiredPairs, func(i, j int) bool {
		if desiredPairs[i].Src != desiredPairs[j].Src {
			return desiredPairs[i].Src < desiredPairs[j].Src
		}
		return desiredPairs[i].Dst < desiredPairs[j].Dst
	})
	for _, p := range desiredPairs {
		want := desired[p]
		if cur, ok := existingStructure[p]; ok && cur.Source == want.Source && cur.Weight == want.Weight {
			continue
		}
		if err := s.St.UpsertActivationEdge(ctx, want); err != nil {
			return err
		}
		changed = true
		_ = s.audit(ctx, "system", "activation_structure_edge_added", "activation_edge", p.Src+"->"+p.Dst, k.ACLPolicyID, "allow",
			fmt.Sprintf("source=structure weight=%.3f reason=same_source_document source_document_id=%s", want.Weight, docID))
	}
	// Remove stale structure edges touching these members that are not in the
	// desired set (e.g. after a re-import with different page evidence).
	stale := make([]orderedEdgePair, 0)
	for p := range existingStructure {
		if !memberSet[p.Src] && !memberSet[p.Dst] {
			continue
		}
		if _, ok := desired[p]; !ok {
			stale = append(stale, p)
		}
	}
	sort.Slice(stale, func(i, j int) bool {
		if stale[i].Src != stale[j].Src {
			return stale[i].Src < stale[j].Src
		}
		return stale[i].Dst < stale[j].Dst
	})
	for _, p := range stale {
		ok, derr := s.St.DeleteActivationEdge(ctx, p.Src, p.Dst, "explicit_link")
		if derr != nil {
			return derr
		}
		if !ok {
			continue
		}
		changed = true
		_ = s.audit(ctx, "system", "activation_structure_edge_removed", "activation_edge", p.Src+"->"+p.Dst, k.ACLPolicyID, "allow",
			fmt.Sprintf("source=structure weight=%.3f reason=stale_source_document_edge source_document_id=%s", existingStructure[p].Weight, docID))
	}
	if changed {
		s.invalidateActivation()
	}
	// Enforce the total explicit neighbour cap after adding structure links.
	if _, err := s.reconcileExplicitNeighborCaps(ctx, memberSet); err != nil {
		return err
	}
	return nil
}

// AddManualLink creates a symmetric explicit_link/source=manual edge of weight
// 0.8 between two knowledge items in the same ACL. It enforces the per-node
// manual cap (10) and total explicit neighbour cap (20) by keeping the highest
// weight links and breaking ties by stable neighbour id ascending. Adding a
// link that would itself be truncated is rejected without mutating the graph.
func (s *Service) AddManualLink(ctx context.Context, sourceID, targetID, reason, actor string) (ManualLinkResult, error) {
	sourceID, targetID = strings.TrimSpace(sourceID), strings.TrimSpace(targetID)
	reason = strings.TrimSpace(reason)
	if reason == "" {
		reason = "manual"
	}
	if sourceID == "" || targetID == "" {
		return ManualLinkResult{}, errors.New("source and target knowledge ids are required")
	}
	if sourceID == targetID {
		return ManualLinkResult{}, ErrManualLinkSelf
	}
	src, err := s.St.GetKnowledge(ctx, sourceID)
	if err != nil {
		return ManualLinkResult{}, err
	}
	tgt, err := s.St.GetKnowledge(ctx, targetID)
	if err != nil {
		return ManualLinkResult{}, err
	}
	if src.ACLPolicyID != tgt.ACLPolicyID {
		return ManualLinkResult{}, ErrManualLinkCrossACL
	}

	all, err := s.St.ListActivationEdges(ctx)
	if err != nil {
		return ManualLinkResult{}, err
	}
	explicit := make([]domain.ActivationEdge, 0, len(all))
	explicitMap := map[orderedEdgePair]domain.ActivationEdge{}
	for _, e := range all {
		if e.EdgeType != "explicit_link" {
			continue
		}
		explicit = append(explicit, e)
		explicitMap[orderedEdgePair{Src: e.SrcID, Dst: e.DstID}] = e
	}
	// Idempotent when the pair already has an explicit link (manual or any
	// other source). Existing provenance/weight is preserved.
	if ab, okAB := explicitMap[orderedEdgePair{Src: sourceID, Dst: targetID}]; okAB {
		return ManualLinkResult{SourceID: sourceID, TargetID: targetID, EdgeType: "explicit_link", Source: ab.Source, Weight: ab.Weight, Reason: reason, Created: false}, nil
	}
	if ba, okBA := explicitMap[orderedEdgePair{Src: targetID, Dst: sourceID}]; okBA {
		return ManualLinkResult{SourceID: sourceID, TargetID: targetID, EdgeType: "explicit_link", Source: ba.Source, Weight: ba.Weight, Reason: reason, Created: false}, nil
	}

	ts := domain.Now()
	newAB := domain.ActivationEdge{SrcID: sourceID, DstID: targetID, EdgeType: "explicit_link", Weight: manualLinkWeight, Source: "manual", UpdatedAt: ts}
	newBA := domain.ActivationEdge{SrcID: targetID, DstID: sourceID, EdgeType: "explicit_link", Weight: manualLinkWeight, Source: "manual", UpdatedAt: ts}
	candidates := make([]domain.ActivationEdge, 0, len(explicit)+2)
	candidates = append(candidates, explicit...)
	candidates = append(candidates, newAB, newBA)
	scope := map[string]bool{sourceID: true, targetID: true}
	kept, removed := reconcileExplicitEdges(candidates, scope)
	keptSet := make(map[orderedEdgePair]bool, len(kept))
	for _, e := range kept {
		keptSet[orderedEdgePair{Src: e.SrcID, Dst: e.DstID}] = true
	}
	if !keptSet[orderedEdgePair{Src: sourceID, Dst: targetID}] || !keptSet[orderedEdgePair{Src: targetID, Dst: sourceID}] {
		return ManualLinkResult{}, ErrManualLinkCapExceeded
	}

	// Apply cap removals of pre-existing explicit links, then the new pair.
	for _, e := range removed {
		p := orderedEdgePair{Src: e.SrcID, Dst: e.DstID}
		if _, existed := explicitMap[p]; !existed {
			continue
		}
		ok, derr := s.St.DeleteActivationEdge(ctx, e.SrcID, e.DstID, "explicit_link")
		if derr != nil {
			return ManualLinkResult{}, derr
		}
		if ok {
			_ = s.audit(ctx, "system", "activation_explicit_link_cap_pruned", "activation_edge", e.SrcID+"->"+e.DstID, src.ACLPolicyID, "allow",
				fmt.Sprintf("source=%s weight=%.3f neighbor=%s reason=manual_link_cap target=%s", e.Source, e.Weight, e.DstID, targetID))
		}
	}
	for _, e := range []domain.ActivationEdge{newAB, newBA} {
		if err := s.St.UpsertActivationEdge(ctx, e); err != nil {
			return ManualLinkResult{}, err
		}
	}
	s.invalidateActivation()
	_ = s.audit(ctx, actor, "activation_manual_link_added", "activation_edge", sourceID+"<->"+targetID, src.ACLPolicyID, "allow",
		fmt.Sprintf("target_id=%s source=manual weight=%.3f reason=%s operator=%s", targetID, manualLinkWeight, reason, actor))
	return ManualLinkResult{SourceID: sourceID, TargetID: targetID, EdgeType: "explicit_link", Source: "manual", Weight: manualLinkWeight, Reason: reason, Created: true}, nil
}

// RemoveManualLink deletes both directions of a manual link and audits the
// removal. It is idempotent: removing a pair with no manual link reports
// deleted=false without error. Non-manual explicit links are never touched.
func (s *Service) RemoveManualLink(ctx context.Context, sourceID, targetID, actor string) (bool, error) {
	sourceID, targetID = strings.TrimSpace(sourceID), strings.TrimSpace(targetID)
	if sourceID == "" || targetID == "" {
		return false, errors.New("source and target knowledge ids are required")
	}
	if sourceID == targetID {
		return false, ErrManualLinkSelf
	}
	src, err := s.St.GetKnowledge(ctx, sourceID)
	if err != nil {
		return false, err
	}
	tgt, err := s.St.GetKnowledge(ctx, targetID)
	if err != nil {
		return false, err
	}
	if src.ACLPolicyID != tgt.ACLPolicyID {
		return false, ErrManualLinkCrossACL
	}
	all, err := s.St.ListActivationEdges(ctx)
	if err != nil {
		return false, err
	}
	removed := false
	for _, dir := range [][2]string{{sourceID, targetID}, {targetID, sourceID}} {
		for _, e := range all {
			if e.EdgeType != "explicit_link" || e.Source != "manual" || e.SrcID != dir[0] || e.DstID != dir[1] {
				continue
			}
			ok, derr := s.St.DeleteActivationEdge(ctx, dir[0], dir[1], "explicit_link")
			if derr != nil {
				return removed, derr
			}
			if ok {
				removed = true
			}
		}
	}
	if removed {
		s.invalidateActivation()
		_ = s.audit(ctx, actor, "activation_manual_link_removed", "activation_edge", sourceID+"<->"+targetID, src.ACLPolicyID, "allow",
			fmt.Sprintf("target_id=%s source=manual reason=manual_remove operator=%s", targetID, actor))
	}
	return removed, nil
}

// ListKnowledgeLinks returns the outgoing explicit links of one knowledge item
// (manual and non-manual), ordered by target id.
func (s *Service) ListKnowledgeLinks(ctx context.Context, knowledgeID string) ([]KnowledgeLink, error) {
	knowledgeID = strings.TrimSpace(knowledgeID)
	k, err := s.St.GetKnowledge(ctx, knowledgeID)
	if err != nil {
		return nil, err
	}
	all, err := s.St.ListActivationEdges(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]KnowledgeLink, 0)
	for _, e := range all {
		if e.EdgeType != "explicit_link" || e.SrcID != k.ID {
			continue
		}
		out = append(out, KnowledgeLink{TargetID: e.DstID, EdgeType: e.EdgeType, Source: e.Source, Weight: e.Weight, UpdatedAt: e.UpdatedAt, Manual: e.Source == "manual"})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].TargetID < out[j].TargetID })
	return out, nil
}
