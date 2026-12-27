package service

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/Jarcem/S.E.A.N/internal/domain"
)

// Wiki impact relations. They are stable identifiers used by tests and by the
// admin UI; free-form reasons carry the concrete evidence (ids, edge sources).
const (
	WikiImpactDirect            = "direct"
	WikiImpactExplicitLink      = "explicit_link"
	WikiImpactSharedSource      = "shared_source_document"
	WikiImpactSameProjectDomain = "same_project_domain"
	WikiImpactConflict          = "conflict"
	WikiImpactDecisionTicket    = "decision_ticket"
	WikiImpactWikiInternalLink  = "wiki_internal_link"
	WikiImpactWikiBacklink      = "wiki_backlink"
)

// WikiImpactItem is one node returned by impact analysis. The target node is
// reported separately; every affected item is distinct and ACL-compatible with
// the target.
type WikiImpactItem struct {
	NodeID      string   `json:"node_id"`
	KnowledgeID string   `json:"knowledge_id,omitempty"`
	Title       string   `json:"title,omitempty"`
	ACLPolicyID string   `json:"acl_policy_id,omitempty"`
	Relations   []string `json:"relations"`
	Reasons     []string `json:"reasons"`
	WikiExists  bool     `json:"wiki_exists"`
}

// WikiImpact is the deterministic result of AnalyzeWikiImpact: the target node
// plus the sorted set of affected nodes with their reasons.
type WikiImpact struct {
	Target          WikiImpactItem   `json:"target"`
	Affected        []WikiImpactItem `json:"affected"`
	AffectedNodeIDs []string         `json:"affected_node_ids"`
	GeneratedAt     string           `json:"generated_at"`
}

type wikiImpactAccumulator struct {
	targetID string
	items    map[string]*WikiImpactItem
}

func newWikiImpactAccumulator(targetID string) *wikiImpactAccumulator {
	return &wikiImpactAccumulator{targetID: targetID, items: map[string]*WikiImpactItem{}}
}

func (a *wikiImpactAccumulator) add(k domain.Knowledge, relation, reason string, wikiExists bool) {
	nodeID := k.NodeID
	if nodeID == "" {
		nodeID = k.ID
	}
	if nodeID == "" || nodeID == a.targetID {
		return
	}
	item, ok := a.items[nodeID]
	if !ok {
		item = &WikiImpactItem{NodeID: nodeID, KnowledgeID: k.ID, Title: k.Title, ACLPolicyID: k.ACLPolicyID, WikiExists: wikiExists}
		a.items[nodeID] = item
	}
	item.Relations = appendUniqueSorted(item.Relations, relation)
	item.Reasons = appendUniqueSorted(item.Reasons, reason)
}

func appendUniqueSorted(list []string, value string) []string {
	if value == "" {
		return list
	}
	for _, v := range list {
		if v == value {
			return list
		}
	}
	list = append(list, value)
	sort.Strings(list)
	return list
}

// sameWikiACL is deliberately strict: an empty ACL never matches another item,
// so legacy/unowned rows can never widen the impact set.
func sameWikiACL(targetACL, otherACL string) bool {
	return targetACL != "" && targetACL == otherACL
}

// AnalyzeWikiImpact returns the target node plus every deterministically
// derivable affected node, restricted to the target's ACL policy:
//
//   - direct knowledge node (the target itself);
//   - explicit_link activation edges (source non-feedback, both directions);
//   - knowledge sharing a non-empty source_document_id;
//   - knowledge in the same project/knowledge_domain (the knowledge_version
//     history family; project_id is required so unrelated rows cannot leak in);
//   - open/closed conflict peers and decision_ticket references;
//   - wiki page internal links ([[node]] / (wiki:node)) and backlinks parsed
//     from the current formal wiki content.
//
// The result is sorted by node id and reasons are deduplicated/sorted, so two
// calls against identical state return identical output.
func (s *Service) AnalyzeWikiImpact(ctx context.Context, knowledgeID string) (WikiImpact, error) {
	knowledgeID = strings.TrimSpace(knowledgeID)
	if knowledgeID == "" {
		return WikiImpact{}, errors.New("knowledge_id is required")
	}
	target, err := s.St.GetKnowledge(ctx, knowledgeID)
	if err != nil {
		return WikiImpact{}, err
	}
	targetNode := target.NodeID
	if targetNode == "" {
		targetNode = target.ID
	}
	accum := newWikiImpactAccumulator(targetNode)

	// Wiki node existence is read once and reused for every item.
	wikiNodes := map[string]bool{}
	if s.Wiki != nil {
		if nodes, lerr := s.Wiki.List(); lerr == nil {
			for _, n := range nodes {
				wikiNodes[n.NodeID] = true
			}
		}
	}
	targetItem := WikiImpactItem{
		NodeID:      targetNode,
		KnowledgeID: target.ID,
		Title:       target.Title,
		ACLPolicyID: target.ACLPolicyID,
		Relations:   []string{WikiImpactDirect},
		Reasons:     []string{"knowledge node " + target.ID},
		WikiExists:  wikiNodes[targetNode],
	}

	// Only knowledge in the target's ACL can be part of the result set.
	all := []domain.Knowledge{target}
	if target.ACLPolicyID != "" {
		if listed, lerr := s.St.ListKnowledge(ctx, []string{target.ACLPolicyID}, "", "", true); lerr == nil {
			all = listed
		}
	}
	byID := make(map[string]domain.Knowledge, len(all))
	byNode := make(map[string]domain.Knowledge, len(all))
	for _, k := range all {
		if !sameWikiACL(target.ACLPolicyID, k.ACLPolicyID) {
			continue
		}
		byID[k.ID] = k
		node := k.NodeID
		if node == "" {
			node = k.ID
		}
		byNode[node] = k
		byNode[k.ID] = k
	}
	resolve := func(id string) (domain.Knowledge, bool) {
		if k, ok := byID[id]; ok {
			return k, true
		}
		k, ok := byNode[id]
		return k, ok
	}

	// 1) explicit_link edges, non-feedback, both directions.
	if edges, eerr := s.St.ListActivationEdgesByType(ctx, "explicit_link"); eerr == nil {
		for _, e := range edges {
			if strings.EqualFold(strings.TrimSpace(e.Source), "feedback") {
				continue
			}
			var otherID, direction string
			switch {
			case e.SrcID == target.ID || e.SrcID == targetNode:
				otherID, direction = e.DstID, "outgoing"
			case e.DstID == target.ID || e.DstID == targetNode:
				otherID, direction = e.SrcID, "incoming"
			default:
				continue
			}
			other, ok := resolve(otherID)
			if !ok || !sameWikiACL(target.ACLPolicyID, other.ACLPolicyID) {
				continue
			}
			accum.add(other, WikiImpactExplicitLink,
				fmt.Sprintf("explicit_link %s edge %s->%s (source=%s, type=%s)", direction, e.SrcID, e.DstID, e.Source, e.EdgeType),
				wikiNodes[nodeOf(other)])
		}
	}

	// 2) shared non-empty source_document_id.
	if srcDoc := strings.TrimSpace(target.SourceDocumentID); srcDoc != "" {
		for _, k := range all {
			if k.ID == target.ID || k.SourceDocumentID == "" || k.SourceDocumentID != srcDoc {
				continue
			}
			if !sameWikiACL(target.ACLPolicyID, k.ACLPolicyID) {
				continue
			}
			accum.add(k, WikiImpactSharedSource, "same source_document_id="+srcDoc, wikiNodes[nodeOf(k)])
		}
	}

	// 3) same project + domain knowledge_version family.
	if strings.TrimSpace(target.ProjectID) != "" {
		for _, k := range all {
			if k.ID == target.ID || k.ProjectID != target.ProjectID || k.KnowledgeDomain != target.KnowledgeDomain {
				continue
			}
			if !sameWikiACL(target.ACLPolicyID, k.ACLPolicyID) {
				continue
			}
			accum.add(k, WikiImpactSameProjectDomain,
				fmt.Sprintf("same project=%s domain=%s (knowledge_version history; current version %d)", k.ProjectID, k.KnowledgeDomain, k.Version),
				wikiNodes[nodeOf(k)])
		}
	}

	// 4) conflicts and conflict decision tickets.
	if conflicts, cerr := s.St.ListKnowledgeConflictsForKnowledge(ctx, target.ID); cerr == nil {
		for _, c := range conflicts {
			peerID := c.OtherKnowledgeID
			direction := "other side"
			if c.OtherKnowledgeID == target.ID && c.KnowledgeID != target.ID {
				peerID = c.KnowledgeID
				direction = "candidate side"
			}
			if peerID == "" || peerID == target.ID {
				continue
			}
			peer, ok := resolve(peerID)
			if !ok || !sameWikiACL(target.ACLPolicyID, peer.ACLPolicyID) {
				continue
			}
			reason := fmt.Sprintf("conflict %s (%s, status=%s, target on %s)", c.ID, c.ConflictType, c.Status, direction)
			if c.DecisionTicketID != "" {
				reason += " decision_ticket=" + c.DecisionTicketID
			}
			accum.add(peer, WikiImpactConflict, reason, wikiNodes[nodeOf(peer)])
			if c.DecisionTicketID != "" {
				accum.add(peer, WikiImpactDecisionTicket, "conflict decision_ticket="+c.DecisionTicketID, wikiNodes[nodeOf(peer)])
			}
		}
	}
	if tickets, terr := s.St.ListDecisionTicketsForKnowledge(ctx, target.ID, 100); terr == nil {
		for _, t := range tickets {
			targetItem.Relations = appendUniqueSorted(targetItem.Relations, WikiImpactDecisionTicket)
			targetItem.Reasons = appendUniqueSorted(targetItem.Reasons, fmt.Sprintf("decision_ticket %s kind=%s status=%s", t.ID, t.Kind, t.Status))
		}
	}

	// 5) wiki page internal links and backlinks.
	if s.Wiki != nil {
		if content, _, rerr := s.Wiki.Read(targetNode); rerr == nil {
			for _, linkedID := range parseWikiNodeLinks(content) {
				if linkedID == targetNode || linkedID == target.ID {
					continue
				}
				other, ok := resolve(linkedID)
				if !ok || !sameWikiACL(target.ACLPolicyID, other.ACLPolicyID) {
					continue
				}
				accum.add(other, WikiImpactWikiInternalLink,
					"wiki page "+targetNode+" links to "+linkedID, wikiNodes[nodeOf(other)])
			}
		}
		for nodeID := range wikiNodes {
			if nodeID == targetNode {
				continue
			}
			content, _, rerr := s.Wiki.Read(nodeID)
			if rerr != nil {
				continue
			}
			for _, linkedID := range parseWikiNodeLinks(content) {
				if linkedID != targetNode && linkedID != target.ID {
					continue
				}
				other, ok := resolve(nodeID)
				if !ok || !sameWikiACL(target.ACLPolicyID, other.ACLPolicyID) {
					continue
				}
				accum.add(other, WikiImpactWikiBacklink,
					"wiki page "+nodeID+" links to "+targetNode, true)
				break
			}
		}
	}

	affected := make([]WikiImpactItem, 0, len(accum.items))
	nodeIDs := make([]string, 0, len(accum.items))
	for _, item := range accum.items {
		affected = append(affected, *item)
		nodeIDs = append(nodeIDs, item.NodeID)
	}
	sort.Slice(affected, func(i, j int) bool { return affected[i].NodeID < affected[j].NodeID })
	sort.Strings(nodeIDs)
	return WikiImpact{
		Target:          targetItem,
		Affected:        affected,
		AffectedNodeIDs: nodeIDs,
		GeneratedAt:     time.Now().UTC().Format(time.RFC3339),
	}, nil
}

// AnalyzeWikiImpacts runs impact analysis for several knowledge ids in the
// given order. Duplicate ids are analyzed once.
func (s *Service) AnalyzeWikiImpacts(ctx context.Context, knowledgeIDs []string) ([]WikiImpact, error) {
	if len(knowledgeIDs) == 0 {
		return nil, errors.New("at least one knowledge_id is required")
	}
	seen := map[string]bool{}
	out := make([]WikiImpact, 0, len(knowledgeIDs))
	for _, id := range knowledgeIDs {
		id = strings.TrimSpace(id)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		res, err := s.AnalyzeWikiImpact(ctx, id)
		if err != nil {
			return nil, err
		}
		out = append(out, res)
	}
	return out, nil
}

func nodeOf(k domain.Knowledge) string {
	if k.NodeID != "" {
		return k.NodeID
	}
	return k.ID
}

// wikiRelatedLink is one explicit_link neighbor of a knowledge node.
type wikiRelatedLink struct {
	NodeID      string
	KnowledgeID string
	Title       string
	Source      string
	Direction   string
}

// wikiRelatedLinks returns explicit_link neighbors (non-feedback, both
// directions) inside the same ACL, sorted by node id. It is shared by Link /
// Merge patch generation and by auto classification.
func (s *Service) wikiRelatedLinks(ctx context.Context, k domain.Knowledge) []wikiRelatedLink {
	if k.ACLPolicyID == "" {
		return nil
	}
	edges, err := s.St.ListActivationEdgesByType(ctx, "explicit_link")
	if err != nil {
		return nil
	}
	seen := map[string]bool{}
	var out []wikiRelatedLink
	consider := func(otherID, direction string, e domain.ActivationEdge) {
		if otherID == "" || otherID == k.ID || otherID == nodeOf(k) || seen[otherID] {
			return
		}
		other, gerr := s.St.GetKnowledge(ctx, otherID)
		if gerr != nil {
			other, gerr = s.St.GetKnowledgeByNode(ctx, otherID)
		}
		if gerr != nil || !sameWikiACL(k.ACLPolicyID, other.ACLPolicyID) {
			return
		}
		seen[otherID] = true
		out = append(out, wikiRelatedLink{NodeID: nodeOf(other), KnowledgeID: other.ID, Title: other.Title, Source: e.Source, Direction: direction})
	}
	for _, e := range edges {
		if strings.EqualFold(strings.TrimSpace(e.Source), "feedback") {
			continue
		}
		if e.SrcID == k.ID || e.SrcID == nodeOf(k) {
			consider(e.DstID, "outgoing", e)
		}
		if e.DstID == k.ID || e.DstID == nodeOf(k) {
			consider(e.SrcID, "incoming", e)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].NodeID < out[j].NodeID })
	return out
}

// wikiOpenConflicts returns open conflicts that reference k on either side whose
// peer is readable inside the same ACL. Cross-ACL conflict peers are skipped so
// patch prompts and drafts never carry another ACL's identifiers/content.
func (s *Service) wikiOpenConflicts(ctx context.Context, k domain.Knowledge) []domain.KnowledgeConflict {
	conflicts, err := s.St.ListKnowledgeConflictsForKnowledge(ctx, k.ID)
	if err != nil {
		return nil
	}
	out := make([]domain.KnowledgeConflict, 0, len(conflicts))
	for _, c := range conflicts {
		if c.Status != "open" {
			continue
		}
		peerID := c.OtherKnowledgeID
		if peerID == k.ID {
			peerID = c.KnowledgeID
		}
		if peerID == "" || peerID == k.ID {
			continue
		}
		peer, perr := s.St.GetKnowledge(ctx, peerID)
		if perr != nil || !sameWikiACL(k.ACLPolicyID, peer.ACLPolicyID) {
			continue
		}
		out = append(out, c)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

var (
	wikiBracketLinkRe = regexp.MustCompile(`\[\[([A-Za-z0-9_.\-]+)(?:\|[^\]]*)?\]\]`)
	wikiParenLinkRe   = regexp.MustCompile(`\]\(\s*(?:wiki:|/wiki/|/api/admin/wiki/)([A-Za-z0-9_.\-]+)(?:[#?][^)]*)?\s*\)`)
)

// parseWikiNodeLinks extracts internal wiki link targets from page content.
// Supported forms are [[node_id]], [title](wiki:node_id), (/wiki/node_id) and
// (/api/admin/wiki/node_id). External URLs and anything unparsable are ignored.
// Results are unique and sorted.
func parseWikiNodeLinks(content string) []string {
	set := map[string]bool{}
	for _, m := range wikiBracketLinkRe.FindAllStringSubmatch(content, -1) {
		if len(m) > 1 {
			set[strings.TrimSpace(m[1])] = true
		}
	}
	for _, m := range wikiParenLinkRe.FindAllStringSubmatch(content, -1) {
		if len(m) > 1 {
			set[strings.TrimSpace(m[1])] = true
		}
	}
	delete(set, "")
	out := make([]string, 0, len(set))
	for id := range set {
		out = append(out, id)
	}
	sort.Strings(out)
	return out
}
