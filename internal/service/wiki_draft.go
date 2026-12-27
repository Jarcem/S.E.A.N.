package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/Jarcem/S.E.A.N/internal/domain"
)

// ErrDraftState marks invalid draft lifecycle transitions (approve/reject/
// apply/rollback from a status that does not allow the operation).
var ErrDraftState = errors.New("wiki draft state conflict")

// GenerateWikiDraft asks the LLM to refine one knowledge summary and records it as
// a pending Wiki-M Update draft (draft/formal area). It is the original
// summary-refinement entry point and remains backward compatible; new callers
// should use GenerateWikiPatch for the complete patch model.
func (s *Service) GenerateWikiDraft(ctx context.Context, knowledgeID, actor string) (domain.WikiDraft, error) {
	if s.LLM == nil {
		return domain.WikiDraft{}, fmt.Errorf("llm unavailable")
	}
	k, err := s.St.GetKnowledge(ctx, knowledgeID)
	if err != nil {
		return domain.WikiDraft{}, err
	}
	summary, err := s.refineWikiSummary(ctx, k)
	if err != nil {
		return domain.WikiDraft{}, err
	}
	if summary == "" || strings.TrimSpace(summary) == strings.TrimSpace(k.Summary) {
		return domain.WikiDraft{}, fmt.Errorf("no meaningful summary change")
	}
	base := ""
	if s.Wiki != nil {
		_, hash, _ := s.Wiki.Read(k.NodeID)
		base = hash
	}
	now := domain.Now()
	content := "# " + k.Title + "\n\n" + summary + "\n"
	d := domain.WikiDraft{ID: domain.NewID("wd"), KnowledgeID: k.ID, NodeID: k.NodeID, Content: content, BaseCommit: base, Status: "draft", Reason: "llm refinement", PatchType: domain.WikiPatchUpdate, EvidenceIDs: encodeWikiIDList(s.defaultWikiEvidenceIDs(ctx, k)), Confidence: k.Confidence, CreatedBy: actor, CreatedAt: now, UpdatedAt: now}
	if err := s.St.InsertWikiDraft(ctx, d); err != nil {
		return d, err
	}
	_ = s.audit(ctx, actor, "wiki_draft_created", "wiki_draft", d.ID, k.ACLPolicyID, "allow", "")
	return d, nil
}

func (s *Service) refineWikiSummary(ctx context.Context, k domain.Knowledge) (string, error) {
	system := "You refine a shared-memory knowledge summary for an LLM-Wiki page. Respond with JSON only: {\"summary\": string}. Preserve facts and scope; do not invent evidence."
	payload, _ := json.Marshal(map[string]string{"title": k.Title, "summary": k.Summary, "project_id": k.ProjectID, "knowledge_domain": k.KnowledgeDomain})
	out, _, err := s.completeLLM(ctx, llmCallMetaFor(ctx, llmPurposeWiki, k.ProjectID, k.KnowledgeDomain), system, string(payload))
	if err != nil {
		return "", err
	}
	out = strings.TrimSpace(out)
	if i := strings.Index(out, "{"); i >= 0 {
		out = out[i:]
	}
	if i := strings.LastIndex(out, "}"); i >= 0 {
		out = out[:i+1]
	}
	var r struct {
		Summary string `json:"summary"`
	}
	if err := json.Unmarshal([]byte(out), &r); err != nil {
		return "", err
	}
	return strings.TrimSpace(r.Summary), nil
}

// GetWikiDraft returns one draft/patch record.
func (s *Service) GetWikiDraft(ctx context.Context, draftID string) (domain.WikiDraft, error) {
	d, err := s.St.GetWikiDraft(ctx, draftID)
	if err != nil {
		return d, err
	}
	return normalizeWikiDraftDefaults(d), nil
}

// normalizeWikiDraftDefaults presents legacy rows as Update drafts with empty
// evidence/target lists, so API consumers always see the complete field set.
func normalizeWikiDraftDefaults(d domain.WikiDraft) domain.WikiDraft {
	if strings.TrimSpace(d.PatchType) == "" {
		d.PatchType = domain.WikiPatchUpdate
	}
	if strings.TrimSpace(d.EvidenceIDs) == "" {
		d.EvidenceIDs = "[]"
	}
	if strings.TrimSpace(d.MergeTargets) == "" {
		d.MergeTargets = "[]"
	}
	return d
}

// ApproveWikiDraft marks a draft as approved for manual apply and resolves its
// open wiki_maintenance ticket. It never publishes by itself.
func (s *Service) ApproveWikiDraft(ctx context.Context, draftID, actor string) (domain.WikiDraft, error) {
	d, err := s.St.GetWikiDraft(ctx, draftID)
	if err != nil {
		return d, err
	}
	switch d.Status {
	case "draft", "hold":
	default:
		return d, fmt.Errorf("draft cannot be approved from status %s: %w", d.Status, ErrDraftState)
	}
	d.Status = "approved"
	d.UpdatedAt = domain.Now()
	if err := s.St.UpdateWikiDraft(ctx, d); err != nil {
		return d, err
	}
	s.decideWikiDraftTicket(ctx, d, "approved", actor, "wiki draft approved")
	_ = s.audit(ctx, actor, "wiki_patch_approved", "wiki_draft", d.ID, "", "allow", "patch_type="+wikiDraftPatchTypeOrUpdate(d))
	return d, nil
}

// RejectWikiDraft rejects a pending/held/approved draft, closes its open
// wiki_maintenance ticket and records an audit entry. Published drafts cannot
// be rejected (use RollbackWikiPatch instead).
func (s *Service) RejectWikiDraft(ctx context.Context, draftID, actor string) (domain.WikiDraft, error) {
	d, err := s.St.GetWikiDraft(ctx, draftID)
	if err != nil {
		return d, err
	}
	switch d.Status {
	case "draft", "hold", "approved":
	default:
		return d, fmt.Errorf("draft cannot be rejected from status %s: %w", d.Status, ErrDraftState)
	}
	d.Status = "rejected"
	d.UpdatedAt = domain.Now()
	if err := s.St.UpdateWikiDraft(ctx, d); err != nil {
		return d, err
	}
	s.decideWikiDraftTicket(ctx, d, "rejected", actor, "wiki draft rejected")
	_ = s.audit(ctx, actor, "wiki_patch_rejected", "wiki_draft", d.ID, "", "deny", "patch_type="+wikiDraftPatchTypeOrUpdate(d))
	return d, nil
}

func wikiDraftPatchTypeOrUpdate(d domain.WikiDraft) string {
	if pt, err := NormalizeWikiPatchType(d.PatchType); err == nil {
		return pt
	}
	return strings.TrimSpace(d.PatchType)
}

func (s *Service) decideWikiDraftTicket(ctx context.Context, d domain.WikiDraft, status, actor, note string) {
	if strings.TrimSpace(d.DecisionTicketID) == "" {
		return
	}
	t, err := s.St.GetDecisionTicket(ctx, d.DecisionTicketID)
	if err != nil || t.Status != "open" {
		return
	}
	_, _, _ = s.St.DecideDecisionTicket(ctx, t.ID, status, actor, note)
}

// ApplyWikiDraft applies a pending, held or approved draft. Every patch type
// writes the proposed page body back to knowledge.summary plus chunk 0 and its
// embedding, appends a knowledge_version, bumps the version and commits the
// formal wiki node with patch_id/run_id/evidence_ids metadata. The current wiki
// tip must equal the draft BaseCommit (optimistic lock); otherwise the draft is
// marked stale and nothing is published.
//
// Publish ordering is: (1) knowledge + chunk + version transaction, (2) index
// update, (3) wiki commit, (4) draft status. Failures at (2)/(3) compensate the
// knowledge state back to its pre-apply snapshot; a failure at (4) rolls the
// wiki commit back as far as practical. Expire and Merge remove/redirect
// affected knowledge from the index instead of indexing it.
func (s *Service) ApplyWikiDraft(ctx context.Context, draftID, actor string) (domain.WikiDraft, error) {
	if strings.TrimSpace(actor) == "" {
		actor = "system"
	}
	d, err := s.St.GetWikiDraft(ctx, draftID)
	if err != nil {
		return d, err
	}
	switch d.Status {
	case "draft", "approved", "hold":
	default:
		return d, fmt.Errorf("draft already %s: %w", d.Status, ErrDraftState)
	}
	pt, err := NormalizeWikiPatchType(d.PatchType)
	if err != nil {
		return d, err
	}
	legacy := isLegacyWikiDraft(d)
	k, err := s.St.GetKnowledge(ctx, d.KnowledgeID)
	if err != nil {
		return d, err
	}
	primaryNode := nodeOf(k)
	if strings.TrimSpace(d.NodeID) != "" {
		primaryNode = strings.TrimSpace(d.NodeID)
	}
	primaryK := k
	if pt == domain.WikiPatchMerge && strings.TrimSpace(d.Target) != "" && strings.TrimSpace(d.Target) != primaryNode {
		pk, perr := s.St.GetKnowledgeByNode(ctx, d.Target)
		if perr != nil {
			return d, fmt.Errorf("merge target %q not found: %w", d.Target, perr)
		}
		primaryK = pk
		primaryNode = nodeOf(pk)
	}

	// Optimistic lock: the formal tip must still be exactly BaseCommit.
	currentTip := s.wikiCurrentTip(primaryNode)
	if d.BaseCommit != currentTip {
		d.Status = "stale"
		d.UpdatedAt = domain.Now()
		_ = s.St.UpdateWikiDraft(ctx, d)
		_ = s.audit(ctx, actor, "wiki_patch_stale", "wiki_draft", d.ID, k.ACLPolicyID, "deny", fmt.Sprintf("base=%s current=%s", d.BaseCommit, currentTip))
		return d, fmt.Errorf("%w: draft base %s, current tip %s", ErrWikiDraftStale, d.BaseCommit, currentTip)
	}

	// Re-validate evidence and sensitive content for non-legacy drafts at
	// apply time, so a directly inserted or altered draft cannot bypass the
	// gate. High-risk/confidence gates are generation/auto-publish gates;
	// manual apply by an admin is the human review decision.
	if !legacy {
		if _, invalid := s.validateWikiEvidence(ctx, k, decodeWikiIDList(d.EvidenceIDs)); len(invalid) > 0 {
			return s.holdWikiDraftForApply(ctx, d, k, pt, actor, "invalid evidence ids: "+strings.Join(invalid, ","), fmt.Errorf("%w: %s", ErrWikiPatchEvidence, strings.Join(invalid, ",")))
		}
		if wikiContentHasSensitive(d.Content) {
			return s.holdWikiDraftForApply(ctx, d, k, pt, actor, "sensitive content (secret/credential pattern) detected", ErrWikiPatchSensitive)
		}
	}

	summary := wikiDraftSummary(d.Content)
	if strings.TrimSpace(summary) == "" {
		_ = s.St.UpdateWikiDraftStatus(ctx, d.ID, "rejected")
		d.Status = "rejected"
		return d, fmt.Errorf("draft has no summary")
	}

	switch pt {
	case domain.WikiPatchExpire:
		return s.applyWikiExpireDraft(ctx, d, primaryK, pt, summary, actor, legacy)
	case domain.WikiPatchMerge:
		return s.applyWikiMergeDraft(ctx, d, primaryK, primaryNode, pt, summary, actor, legacy)
	default:
		return s.applyWikiRegularDraft(ctx, d, primaryK, primaryNode, pt, summary, actor, legacy)
	}
}

func (s *Service) holdWikiDraftForApply(ctx context.Context, d domain.WikiDraft, k domain.Knowledge, pt, actor, reason string, cause error) (domain.WikiDraft, error) {
	d.Status = "hold"
	d.UpdatedAt = domain.Now()
	if strings.TrimSpace(d.DecisionTicketID) == "" {
		now := domain.Now()
		ticket := domain.DecisionTicket{
			ID:          domain.NewID("ticket"),
			KnowledgeID: k.ID,
			Kind:        wikiDecisionTicketWiki,
			Reason:      truncateRunes(fmt.Sprintf("wiki draft %s (%s) blocked at apply: %s", d.ID, pt, reason), 2000),
			Status:      "open",
			CreatedBy:   actor,
			CreatedAt:   now,
		}
		if terr := s.St.CreateDecisionTicket(ctx, ticket); terr == nil {
			d.DecisionTicketID = ticket.ID
		}
	}
	_ = s.St.UpdateWikiDraft(ctx, d)
	_ = s.audit(ctx, actor, "wiki_draft_held", "wiki_draft", d.ID, k.ACLPolicyID, "hold", reason)
	if cause == nil {
		cause = errors.New(reason)
	}
	return d, cause
}

// wikiDraftChunks returns the current chunks and a copy of chunk 0 (for
// compensation) plus the pre-apply knowledge snapshot.
func wikiDraftChunks(ctx context.Context, st interface {
	GetKnowledgeChunks(context.Context, string) ([]domain.KnowledgeChunk, error)
}, k domain.Knowledge) ([]domain.KnowledgeChunk, *domain.KnowledgeChunk, domain.Knowledge, error) {
	chunks, err := st.GetKnowledgeChunks(ctx, k.ID)
	if err != nil {
		return nil, nil, k, err
	}
	var first *domain.KnowledgeChunk
	if len(chunks) > 0 {
		c := chunks[0]
		first = &c
	}
	return chunks, first, k, nil
}

func (s *Service) wikiPatchMeta(d domain.WikiDraft, k domain.Knowledge, pt string) map[string]string {
	meta := map[string]string{
		"knowledge_id":     k.ID,
		"project_id":       k.ProjectID,
		"knowledge_domain": k.KnowledgeDomain,
		"version":          fmt.Sprint(k.Version),
		"confidence":       fmt.Sprintf("%.3f", k.Confidence),
		"status":           k.Status,
		"created_at":       k.CreatedAt,
		"patch_id":         d.ID,
		"patch_type":       pt,
		"run_id":           d.RunID,
		"evidence_ids":     d.EvidenceIDs,
		"base_commit":      d.BaseCommit,
	}
	if d.Target != "" {
		meta["target"] = d.Target
	}
	if strings.TrimSpace(d.MergeTargets) != "" && strings.TrimSpace(d.MergeTargets) != "[]" {
		meta["merge_targets"] = d.MergeTargets
	}
	return meta
}

func (s *Service) writeWikiCommit(ctx context.Context, nodeID, content string, meta map[string]string) (string, error) {
	if s.Wiki == nil {
		return "", nil
	}
	return s.Wiki.Write(nodeID, content, meta)
}

// applyWikiRegularDraft handles Create/Update/Link/Correct/Conflict. The
// draft's page content is written to the wiki; the page body is written back
// to knowledge.summary, chunk 0 and the index when the knowledge is active.
func (s *Service) applyWikiRegularDraft(ctx context.Context, d domain.WikiDraft, k domain.Knowledge, primaryNode, pt, summary, actor string, legacy bool) (domain.WikiDraft, error) {
	chunks, oldChunk, oldK, err := wikiDraftChunks(ctx, s.St, k)
	if err != nil {
		return d, err
	}
	newK := k
	newK.Summary = truncateRunes(strings.TrimSpace(summary), wikiPatchMaxSummaryRunes)
	newK.Version = k.Version + 1
	newK.UpdatedAt = domain.Now()

	chunk, err := s.persistKnowledgeEdit(ctx, newK, chunks, actor)
	if err != nil {
		return d, err
	}
	indexed := false
	if chunk != nil && newK.Status == "active" {
		if ierr := s.indexKnowledge(ctx, newK, []domain.KnowledgeChunk{*chunk}); ierr != nil {
			s.compensateWikiKnowledge(ctx, oldK, oldChunk, false)
			_ = s.audit(ctx, actor, "wiki_index_error", "wiki_draft", d.ID, k.ACLPolicyID, "deny", "index.update: "+ierr.Error())
			return d, ierr
		}
		indexed = true
	}
	publishedCommit := ""
	if newK.Status == "active" {
		content := d.Content
		if legacy {
			content = wikiPageFromSummary(newK.Title, newK.Summary)
		}
		hash, werr := s.writeWikiCommit(ctx, primaryNode, content, s.wikiPatchMeta(d, newK, pt))
		if werr != nil {
			s.compensateWikiKnowledge(ctx, oldK, oldChunk, indexed)
			_ = s.audit(ctx, actor, "wiki_publish_error", "wiki_draft", d.ID, k.ACLPolicyID, "deny", "wiki.write: "+werr.Error())
			return d, werr
		}
		publishedCommit = hash
	}

	d.BeforeKnowledgeVersion = oldK.Version
	d.BeforeKnowledgeStatus = oldK.Status
	d.PublishedVersion = newK.Version
	d.PublishedCommit = publishedCommit
	d.Status = "published"
	d.UpdatedAt = domain.Now()
	if uerr := s.St.UpdateWikiDraft(ctx, d); uerr != nil {
		// The publish happened but the draft could not be finalized; revert
		// the wiki commit and knowledge state so nothing is half-published.
		if publishedCommit != "" {
			if d.BaseCommit != "" {
				_ = s.Wiki.Rollback(primaryNode, d.BaseCommit)
			} else if s.Wiki != nil {
				_ = s.Wiki.Delete(primaryNode)
			}
		}
		s.compensateWikiKnowledge(ctx, oldK, oldChunk, indexed)
		return d, uerr
	}
	if pt == domain.WikiPatchConflict {
		s.resolveWikiConflictAfterApply(ctx, d, k, actor)
	} else {
		s.decideWikiDraftTicket(ctx, d, "approved", actor, "wiki patch applied: "+d.ID)
	}
	_ = s.audit(ctx, actor, "wiki_publish", "knowledge", k.ID, k.ACLPolicyID, "allow",
		fmt.Sprintf("patch_id=%s patch_type=%s commit=%s version=%d", d.ID, pt, publishedCommit, newK.Version))
	_ = s.audit(ctx, actor, "wiki_draft_applied", "wiki_draft", d.ID, k.ACLPolicyID, "allow", "version="+fmt.Sprint(newK.Version))
	return d, nil
}

// applyWikiExpireDraft publishes an Expire patch: the knowledge is transitioned
// to "expired", removed from the search index and the wiki page records the
// expiry while remaining in the version history.
func (s *Service) applyWikiExpireDraft(ctx context.Context, d domain.WikiDraft, k domain.Knowledge, pt, summary, actor string, legacy bool) (domain.WikiDraft, error) {
	chunks, oldChunk, oldK, err := wikiDraftChunks(ctx, s.St, k)
	if err != nil {
		return d, err
	}
	newK := k
	newK.Summary = truncateRunes(strings.TrimSpace(summary), wikiPatchMaxSummaryRunes)
	newK.Version = k.Version + 1
	newK.UpdatedAt = domain.Now()
	newK.Status = "expired"

	if _, perr := s.persistKnowledgeEdit(ctx, newK, chunks, actor); perr != nil {
		return d, perr
	}
	// Expired knowledge must not remain searchable.
	if s.Search != nil {
		if derr := s.Search.DeleteKnowledge(ctx, []string{k.ID}); derr != nil {
			s.compensateWikiKnowledge(ctx, oldK, oldChunk, false)
			_ = s.audit(ctx, actor, "wiki_index_error", "wiki_draft", d.ID, k.ACLPolicyID, "deny", "index.delete(expire): "+derr.Error())
			return d, derr
		}
	}
	content := d.Content
	if legacy {
		content = wikiPageFromSummary(newK.Title, newK.Summary)
	}
	meta := s.wikiPatchMeta(d, newK, pt)
	meta["status"] = "expired"
	hash, werr := s.writeWikiCommit(ctx, nodeOf(k), content, meta)
	if werr != nil {
		s.compensateWikiKnowledge(ctx, oldK, oldChunk, oldK.Status == "active")
		_ = s.audit(ctx, actor, "wiki_publish_error", "wiki_draft", d.ID, k.ACLPolicyID, "deny", "wiki.write(expire): "+werr.Error())
		return d, werr
	}

	d.BeforeKnowledgeVersion = oldK.Version
	d.BeforeKnowledgeStatus = oldK.Status
	d.PublishedVersion = newK.Version
	d.PublishedCommit = hash
	d.Status = "published"
	d.UpdatedAt = domain.Now()
	if uerr := s.St.UpdateWikiDraft(ctx, d); uerr != nil {
		if d.BaseCommit != "" {
			_ = s.Wiki.Rollback(nodeOf(k), d.BaseCommit)
		} else if s.Wiki != nil {
			_ = s.Wiki.Delete(nodeOf(k))
		}
		s.compensateWikiKnowledge(ctx, oldK, oldChunk, oldK.Status == "active")
		return d, uerr
	}
	s.decideWikiDraftTicket(ctx, d, "approved", actor, "wiki patch applied: "+d.ID)
	_ = s.audit(ctx, actor, "wiki_publish", "knowledge", k.ID, k.ACLPolicyID, "allow",
		fmt.Sprintf("patch_id=%s patch_type=%s commit=%s version=%d status=expired", d.ID, pt, hash, newK.Version))
	_ = s.audit(ctx, actor, "wiki_draft_applied", "wiki_draft", d.ID, k.ACLPolicyID, "allow", "version="+fmt.Sprint(newK.Version))
	return d, nil
}

type wikiMergedUndo struct {
	old      domain.Knowledge
	oldChunk *domain.KnowledgeChunk
	oldTip   string
	wrote    bool
}

// applyWikiMergeDraft publishes the combined page on the canonical primary
// node, marks every merged-away node superseded + deindexed, and writes a
// redirect commit (meta redirect_to/merged_into) for each merged node. Any
// failure compensates the primary and every merged target already touched.
func (s *Service) applyWikiMergeDraft(ctx context.Context, d domain.WikiDraft, primaryK domain.Knowledge, primaryNode, pt, summary, actor string, legacy bool) (domain.WikiDraft, error) {
	primaryChunks, primaryOldChunk, oldPrimary, err := wikiDraftChunks(ctx, s.St, primaryK)
	if err != nil {
		return d, err
	}
	primaryOldTip := s.wikiCurrentTip(primaryNode)

	// Resolve and validate merge targets before touching anything.
	targetNodes := decodeWikiIDList(d.MergeTargets)
	ownerNode := strings.TrimSpace(d.NodeID)
	if ownerNode == "" {
		ownerNode = strings.TrimSpace(d.KnowledgeID)
	}
	if ownerNode != "" && ownerNode != primaryNode {
		already := false
		for _, n := range targetNodes {
			if n == ownerNode {
				already = true
			}
		}
		if !already {
			targetNodes = append(targetNodes, ownerNode)
		}
	}
	targets := make([]domain.Knowledge, 0, len(targetNodes))
	undos := make([]wikiMergedUndo, 0, len(targetNodes))
	for _, node := range targetNodes {
		node = strings.TrimSpace(node)
		if node == "" || node == primaryNode {
			continue
		}
		km, gerr := s.St.GetKnowledgeByNode(ctx, node)
		if gerr != nil {
			km, gerr = s.St.GetKnowledge(ctx, node)
		}
		if gerr != nil {
			return d, fmt.Errorf("merge target %q not found: %w", node, gerr)
		}
		if !sameWikiACL(primaryK.ACLPolicyID, km.ACLPolicyID) {
			return d, fmt.Errorf("merge target %q is in a different ACL", node)
		}
		_, oldChunk, _, cerr := wikiDraftChunks(ctx, s.St, km)
		if cerr != nil {
			return d, cerr
		}
		targets = append(targets, km)
		undos = append(undos, wikiMergedUndo{old: km, oldChunk: oldChunk, oldTip: s.wikiCurrentTip(nodeOf(km))})
	}

	// 1) Primary knowledge update + index.
	newPrimary := primaryK
	newPrimary.Summary = truncateRunes(strings.TrimSpace(summary), wikiPatchMaxSummaryRunes)
	newPrimary.Version = primaryK.Version + 1
	newPrimary.UpdatedAt = domain.Now()
	pChunk, perr := s.persistKnowledgeEdit(ctx, newPrimary, primaryChunks, actor)
	if perr != nil {
		return d, perr
	}
	primaryIndexed := false
	if pChunk != nil && newPrimary.Status == "active" {
		if ierr := s.indexKnowledge(ctx, newPrimary, []domain.KnowledgeChunk{*pChunk}); ierr != nil {
			s.compensateWikiKnowledge(ctx, oldPrimary, primaryOldChunk, false)
			_ = s.audit(ctx, actor, "wiki_index_error", "wiki_draft", d.ID, primaryK.ACLPolicyID, "deny", "index.update(merge): "+ierr.Error())
			return d, ierr
		}
		primaryIndexed = true
	}
	// 2) Primary wiki commit.
	primaryCommit := ""
	if newPrimary.Status == "active" {
		content := d.Content
		if legacy {
			content = wikiPageFromSummary(newPrimary.Title, newPrimary.Summary)
		}
		hash, werr := s.writeWikiCommit(ctx, primaryNode, content, s.wikiPatchMeta(d, newPrimary, pt))
		if werr != nil {
			s.compensateWikiKnowledge(ctx, oldPrimary, primaryOldChunk, primaryIndexed)
			_ = s.audit(ctx, actor, "wiki_publish_error", "wiki_draft", d.ID, primaryK.ACLPolicyID, "deny", "wiki.write(merge): "+werr.Error())
			return d, werr
		}
		primaryCommit = hash
	}
	undoAll := func(reason string) {
		if primaryCommit != "" || (s.Wiki != nil && primaryOldTip == "" && newPrimary.Status == "active") {
			if primaryOldTip != "" {
				_ = s.Wiki.Rollback(primaryNode, primaryOldTip)
			} else if s.Wiki != nil {
				_ = s.Wiki.Delete(primaryNode)
			}
		}
		s.compensateWikiKnowledge(ctx, oldPrimary, primaryOldChunk, primaryIndexed)
		for _, u := range undos {
			if !u.wrote {
				continue
			}
			node := nodeOf(u.old)
			if u.oldTip != "" {
				_ = s.Wiki.Rollback(node, u.oldTip)
			} else if s.Wiki != nil {
				_ = s.Wiki.Delete(node)
			}
			s.compensateWikiKnowledge(ctx, u.old, u.oldChunk, u.old.Status == "active")
		}
		_ = s.audit(ctx, actor, "wiki_merge_error", "wiki_draft", d.ID, primaryK.ACLPolicyID, "deny", reason)
	}

	// 3) Merged-away knowledge: superseded + deindexed + redirect commit.
	for i := range targets {
		km := targets[i]
		node := nodeOf(km)
		sup := km
		sup.Status = "superseded"
		sup.Version = km.Version + 1
		sup.UpdatedAt = domain.Now()
		if uerr := s.St.UpdateKnowledge(ctx, sup, actor); uerr != nil {
			undoAll("supersede " + node + ": " + uerr.Error())
			return d, uerr
		}
		undos[i].wrote = true
		if s.Search != nil {
			if derr := s.Search.DeleteKnowledge(ctx, []string{km.ID}); derr != nil {
				undoAll("index.delete(" + node + "): " + derr.Error())
				_ = s.audit(ctx, actor, "wiki_index_error", "wiki_draft", d.ID, km.ACLPolicyID, "deny", "index.delete(merge): "+derr.Error())
				return d, derr
			}
		}
		if s.Wiki != nil {
			redirect := wikiPageFromSummary(km.Title, fmt.Sprintf("> 已合并（Merged）：本页已合并到 [[%s]]，请以该页为准。", primaryNode))
			meta := s.wikiPatchMeta(d, sup, pt)
			meta["status"] = "superseded"
			meta["redirect_to"] = primaryNode
			meta["merged_into"] = primaryNode
			if _, werr := s.writeWikiCommit(ctx, node, redirect, meta); werr != nil {
				undoAll("wiki.write(redirect " + node + "): " + werr.Error())
				return d, werr
			}
		}
		_ = s.audit(ctx, actor, "wiki_merge_target_superseded", "knowledge", km.ID, km.ACLPolicyID, "allow",
			fmt.Sprintf("patch_id=%s merged_into=%s redirect_to=%s version=%d", d.ID, primaryNode, primaryNode, sup.Version))
	}

	d.BeforeKnowledgeVersion = oldPrimary.Version
	d.BeforeKnowledgeStatus = oldPrimary.Status
	d.PublishedVersion = newPrimary.Version
	d.PublishedCommit = primaryCommit
	d.Status = "published"
	d.UpdatedAt = domain.Now()
	if uerr := s.St.UpdateWikiDraft(ctx, d); uerr != nil {
		undoAll("finalize draft: " + uerr.Error())
		return d, uerr
	}
	s.decideWikiDraftTicket(ctx, d, "approved", actor, "wiki patch applied: "+d.ID)
	_ = s.audit(ctx, actor, "wiki_publish", "knowledge", primaryK.ID, primaryK.ACLPolicyID, "allow",
		fmt.Sprintf("patch_id=%s patch_type=%s commit=%s version=%d merged=%d", d.ID, pt, primaryCommit, newPrimary.Version, len(targets)))
	_ = s.audit(ctx, actor, "wiki_draft_applied", "wiki_draft", d.ID, primaryK.ACLPolicyID, "allow", "version="+fmt.Sprint(newPrimary.Version))
	return d, nil
}

// compensateWikiKnowledge restores a knowledge item, its chunk 0 and version
// chain to a pre-apply snapshot. When reindexOld is true the previous state is
// pushed back to the search index (best effort) to undo an already-applied
// index update; non-active states are removed from the index.
func (s *Service) compensateWikiKnowledge(ctx context.Context, oldK domain.Knowledge, oldChunk *domain.KnowledgeChunk, reindexOld bool) {
	_ = s.St.RestoreKnowledgeVersion(ctx, oldK, oldChunk)
	if !reindexOld {
		return
	}
	if oldChunk != nil && oldK.Status == "active" {
		_ = s.indexKnowledge(ctx, oldK, []domain.KnowledgeChunk{*oldChunk})
		return
	}
	if s.Search != nil {
		_ = s.Search.DeleteKnowledge(ctx, []string{oldK.ID})
	}
}

// resolveWikiConflictAfterApply closes open conflicts involving the knowledge
// and marks the held wiki_maintenance ticket as resolved when a human applies a
// Conflict patch. The audit trail keeps the applied resolution.
func (s *Service) resolveWikiConflictAfterApply(ctx context.Context, d domain.WikiDraft, k domain.Knowledge, actor string) {
	now := domain.Now()
	if conflicts, err := s.St.ListKnowledgeConflictsForKnowledge(ctx, k.ID); err == nil {
		for _, c := range conflicts {
			if c.Status != "open" {
				continue
			}
			c.Status = "resolved"
			c.Resolution = "wiki_patch"
			c.ResolvedBy = actor
			c.ResolvedAt = now
			if c.Reason == "" {
				c.Reason = "resolved by wiki patch " + d.ID
			}
			if uerr := s.St.UpdateKnowledgeConflict(ctx, c); uerr == nil {
				_ = s.audit(ctx, actor, "conflict_resolved", "knowledge_conflict", c.ID, "", "allow", "resolution=wiki_patch patch_id="+d.ID)
			}
		}
	}
	s.decideWikiDraftTicket(ctx, d, "approved", actor, "wiki patch applied: "+d.ID)
}

// RollbackWikiPatch reverts one published patch: the formal wiki ref returns to
// the draft BaseCommit (or the node ref is removed for a Create with no base),
// the knowledge summary/status/version are restored from the recorded
// before_knowledge_version row, and the index is synchronised. Merged targets
// of a Merge patch are restored to their pre-merge version and wiki commit on
// a best-effort basis. Only the current tip of a published patch can be rolled
// back, so later patches are never silently discarded.
func (s *Service) RollbackWikiPatch(ctx context.Context, draftID, actor string) (domain.WikiDraft, error) {
	if strings.TrimSpace(actor) == "" {
		actor = "system"
	}
	d, err := s.St.GetWikiDraft(ctx, draftID)
	if err != nil {
		return d, err
	}
	if d.Status != "published" {
		return d, fmt.Errorf("only published wiki patches can be rolled back (status=%s): %w", d.Status, ErrDraftState)
	}
	pt, err := NormalizeWikiPatchType(d.PatchType)
	if err != nil {
		return d, err
	}
	primaryNode := d.NodeID
	if pt == domain.WikiPatchMerge && strings.TrimSpace(d.Target) != "" {
		primaryNode = d.Target
	}
	if strings.TrimSpace(primaryNode) == "" {
		primaryNode = d.KnowledgeID
	}
	primaryK, err := s.St.GetKnowledgeByNode(ctx, primaryNode)
	if err != nil {
		return d, err
	}
	currentTip := s.wikiCurrentTip(primaryNode)
	if d.PublishedCommit != "" && currentTip != d.PublishedCommit {
		return d, fmt.Errorf("wiki patch %s is not the current tip of %s (published=%s current=%s); refusing rollback", d.ID, primaryNode, d.PublishedCommit, currentTip)
	}

	// Build the knowledge restore plan before mutating the wiki.
	var restoreK *domain.Knowledge
	var restoreChunk *domain.KnowledgeChunk
	if d.BeforeKnowledgeVersion > 0 {
		snap, serr := s.St.GetKnowledgeVersion(ctx, primaryK.ID, d.BeforeKnowledgeVersion)
		if serr == nil {
			k := primaryK
			k.Title = snap.Title
			k.Summary = snap.Summary
			k.Status = snap.Status
			// A patch published without a base commit (Create) has no
			// previous page to return to: follow the design by unpublishing
			// the knowledge item (provisional + removed from the index)
			// while still restoring its prior content/version.
			if d.BaseCommit == "" {
				k.Status = "provisional"
			} else if d.BeforeKnowledgeStatus != "" {
				k.Status = d.BeforeKnowledgeStatus
			} else if k.Status == "published" {
				k.Status = "active"
			}
			k.Version = snap.Version
			k.UpdatedAt = domain.Now()
			chunks, cerr := s.St.GetKnowledgeChunks(ctx, primaryK.ID)
			if cerr != nil {
				return d, cerr
			}
			var chunk *domain.KnowledgeChunk
			if len(chunks) > 0 {
				c := chunks[0]
				if vec, verr := s.embedEditedSummary(k.Summary); verr == nil {
					c.Content = k.Summary
					c.ContentHash = sha256Hex([]byte(k.Summary))
					c.Embedding = vec
					chunk = &c
				} else {
					return d, verr
				}
			}
			restoreK = &k
			restoreChunk = chunk
		}
	}

	// 1) Wiki ref rollback.
	if s.Wiki != nil {
		if d.BaseCommit != "" {
			if rerr := s.Wiki.Rollback(primaryNode, d.BaseCommit); rerr != nil {
				return d, rerr
			}
		} else {
			_ = s.Wiki.Delete(primaryNode)
		}
	}

	// 2) Knowledge restore.
	if restoreK != nil {
		if rerr := s.St.RestoreKnowledgeVersion(ctx, *restoreK, restoreChunk); rerr != nil {
			if s.Wiki != nil && d.BaseCommit != "" && currentTip != "" {
				_ = s.Wiki.Rollback(primaryNode, currentTip)
			}
			return d, rerr
		}
		if restoreK.Status == "active" && restoreChunk != nil {
			if ierr := s.indexKnowledge(ctx, *restoreK, []domain.KnowledgeChunk{*restoreChunk}); ierr != nil {
				_ = s.audit(ctx, actor, "wiki_index_error", "wiki_draft", d.ID, restoreK.ACLPolicyID, "deny", "index.restore: "+ierr.Error())
				return d, ierr
			}
		} else if s.Search != nil {
			_ = s.Search.DeleteKnowledge(ctx, []string{restoreK.ID})
		}
	} else {
		// Legacy patch without a recorded prior version: unpublish the
		// knowledge (provisional) and remove it from the index.
		_, _ = s.St.UpdateKnowledgeStatus(ctx, primaryK.ID, "provisional")
		if s.Search != nil {
			_ = s.Search.DeleteKnowledge(ctx, []string{primaryK.ID})
		}
	}

	// 3) Restore merged-away targets of a Merge patch (best effort).
	if pt == domain.WikiPatchMerge {
		s.restoreMergedTargetsOnRollback(ctx, d, primaryNode, actor)
	}

	d.Status = "rolled_back"
	d.UpdatedAt = domain.Now()
	if uerr := s.St.UpdateWikiDraft(ctx, d); uerr != nil {
		return d, uerr
	}
	_ = s.audit(ctx, actor, "wiki_rollback", "wiki_draft", d.ID, primaryK.ACLPolicyID, "allow",
		fmt.Sprintf("patch_id=%s patch_type=%s base_commit=%s restored_version=%d", d.ID, pt, d.BaseCommit, d.BeforeKnowledgeVersion))
	return d, nil
}

// restoreMergedTargetsOnRollback best-effort restores knowledge items that a
// Merge patch marked superseded: the prior active/provisional knowledge_version
// is restored, the index is rebuilt, and the redirect wiki commit is rolled
// back to its parent when possible.
func (s *Service) restoreMergedTargetsOnRollback(ctx context.Context, d domain.WikiDraft, primaryNode, actor string) {
	nodes := decodeWikiIDList(d.MergeTargets)
	if d.NodeID != "" && d.NodeID != primaryNode {
		dup := false
		for _, n := range nodes {
			if n == d.NodeID {
				dup = true
			}
		}
		if !dup {
			nodes = append(nodes, d.NodeID)
		}
	}
	for _, node := range nodes {
		if node == "" || node == primaryNode {
			continue
		}
		km, err := s.St.GetKnowledgeByNode(ctx, node)
		if err != nil {
			continue
		}
		if km.Status != "superseded" {
			continue
		}
		versions, verr := s.St.ListKnowledgeVersions(ctx, km.ID)
		if verr != nil {
			continue
		}
		var snap *domain.KnowledgeVersion
		for i := len(versions) - 1; i >= 0; i-- {
			if versions[i].Version >= km.Version {
				continue
			}
			if versions[i].Status == "active" || versions[i].Status == "provisional" || versions[i].Status == "published" {
				v := versions[i]
				snap = &v
				break
			}
		}
		if snap == nil {
			continue
		}
		restored := km
		restored.Title = snap.Title
		restored.Summary = snap.Summary
		restored.Status = snap.Status
		if restored.Status == "published" {
			restored.Status = "active"
		}
		restored.Version = snap.Version
		restored.UpdatedAt = domain.Now()
		chunks, cerr := s.St.GetKnowledgeChunks(ctx, km.ID)
		if cerr != nil {
			continue
		}
		var chunk *domain.KnowledgeChunk
		if len(chunks) > 0 {
			c := chunks[0]
			if vec, eerr := s.embedEditedSummary(restored.Summary); eerr == nil {
				c.Content = restored.Summary
				c.ContentHash = sha256Hex([]byte(restored.Summary))
				c.Embedding = vec
				chunk = &c
			}
		}
		if rerr := s.St.RestoreKnowledgeVersion(ctx, restored, chunk); rerr != nil {
			continue
		}
		if restored.Status == "active" && chunk != nil {
			_ = s.indexKnowledge(ctx, restored, []domain.KnowledgeChunk{*chunk})
		}
		if s.Wiki != nil {
			if versions, lerr := s.Wiki.Log(node); lerr == nil {
				for i, v := range versions {
					var meta map[string]string
					if json.Unmarshal([]byte(v.Message), &meta) == nil && meta["patch_id"] == d.ID && meta["status"] == "superseded" {
						if i+1 < len(versions) {
							_ = s.Wiki.Rollback(node, versions[i+1].CommitHash)
						} else {
							_ = s.Wiki.Delete(node)
						}
						break
					}
				}
			}
		}
		_ = s.audit(ctx, actor, "wiki_merge_target_restored", "knowledge", km.ID, km.ACLPolicyID, "allow", "patch_id="+d.ID+" version="+fmt.Sprint(restored.Version))
	}
}

// ListWikiDrafts returns wiki drafts filtered by status.
func (s *Service) ListWikiDrafts(ctx context.Context, status string, limit int) ([]domain.WikiDraft, error) {
	items, err := s.St.ListWikiDrafts(ctx, status, limit)
	if err != nil {
		return nil, err
	}
	for i := range items {
		items[i] = normalizeWikiDraftDefaults(items[i])
	}
	return items, nil
}
