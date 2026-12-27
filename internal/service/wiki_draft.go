package service

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/Jarcem/S.E.A.N/internal/domain"
)

// GenerateWikiDraft asks the LLM to refine one knowledge summary and records it as
// a pending Wiki-M draft (draft/formal area).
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
	d := domain.WikiDraft{ID: domain.NewID("wd"), KnowledgeID: k.ID, NodeID: k.NodeID, Content: content, BaseCommit: base, Status: "draft", Reason: "llm refinement", CreatedAt: now, UpdatedAt: now}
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

// ApplyWikiDraft applies a pending draft: it updates the knowledge summary, re-embeds
// the chunk, re-indexes, and rewrites the wiki node (without enqueueing a change).
func (s *Service) ApplyWikiDraft(ctx context.Context, draftID, actor string) (domain.WikiDraft, error) {
	d, err := s.St.GetWikiDraft(ctx, draftID)
	if err != nil {
		return d, err
	}
	if d.Status != "draft" {
		return d, fmt.Errorf("draft already %s", d.Status)
	}
	k, err := s.St.GetKnowledge(ctx, d.KnowledgeID)
	if err != nil {
		return d, err
	}
	summary := d.Content
	if i := strings.Index(d.Content, "\n\n"); i >= 0 {
		summary = strings.TrimSpace(d.Content[i+2:])
	}
	summary = strings.TrimSpace(summary)
	if summary == "" {
		_ = s.St.UpdateWikiDraftStatus(ctx, d.ID, "rejected")
		return d, fmt.Errorf("draft has no summary")
	}
	chunks, err := s.St.GetKnowledgeChunks(ctx, k.ID)
	if err != nil {
		return d, err
	}
	k.Summary = truncateRunes(summary, 8000)
	k.Version++
	k.UpdatedAt = domain.Now()
	// Embed and commit knowledge + version + chunk 0 atomically before indexing
	// or writing the wiki; an empty vector or chunk failure leaves all rows and
	// the draft untouched.
	chunk, err := s.persistKnowledgeEdit(ctx, k, chunks, actor)
	if err != nil {
		return d, err
	}
	if chunk != nil && k.Status == "active" {
		if err := s.indexKnowledge(ctx, k, []domain.KnowledgeChunk{*chunk}); err != nil {
			return d, err
		}
	}
	if k.Status == "active" {
		if err := s.writeWiki(ctx, k); err != nil {
			return d, err
		}
	}
	if err := s.St.UpdateWikiDraftStatus(ctx, d.ID, "published"); err != nil {
		return d, err
	}
	d.Status = "published"
	_ = s.audit(ctx, actor, "wiki_draft_applied", "wiki_draft", d.ID, k.ACLPolicyID, "allow", "version="+fmt.Sprint(k.Version))
	return d, nil
}

// ListWikiDrafts returns wiki drafts filtered by status.
func (s *Service) ListWikiDrafts(ctx context.Context, status string, limit int) ([]domain.WikiDraft, error) {
	return s.St.ListWikiDrafts(ctx, status, limit)
}
