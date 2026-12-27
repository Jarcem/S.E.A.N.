package service

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/Jarcem/S.E.A.N/internal/domain"
)

// EditKnowledgeInput carries the editable knowledge fields from the admin Web UI.
// ValidTo=="" keeps the current value unless ClearValidTo is set; a non-empty
// ValidTo is parsed as RFC3339.
type EditKnowledgeInput struct {
	Title           string
	Summary         string
	ProjectID       string
	KnowledgeDomain string
	ValidTo         string
	ClearValidTo    bool
}

// EditKnowledge applies a manual edit to one knowledge item: bump version, re-run
// the quality gate, re-embed chunk 0, re-index and re-publish the wiki when it
// remains active. It preserves the version chain and audit history.
func (s *Service) EditKnowledge(ctx context.Context, id string, in EditKnowledgeInput, actor string) (domain.Knowledge, error) {
	k, err := s.St.GetKnowledge(ctx, id)
	if err != nil {
		return domain.Knowledge{}, err
	}
	title := truncateRunes(strings.TrimSpace(in.Title), 200)
	summary := truncateRunes(strings.TrimSpace(in.Summary), 8000)
	if title == "" || summary == "" {
		return domain.Knowledge{}, errors.New("title and summary are required")
	}
	if p := strings.TrimSpace(in.ProjectID); p != "" {
		k.ProjectID = p
	}
	if d := strings.TrimSpace(in.KnowledgeDomain); d != "" {
		k.KnowledgeDomain = d
	}
	if in.ClearValidTo {
		k.ValidTo = nil
	} else if v := strings.TrimSpace(in.ValidTo); v != "" {
		ts, err := time.Parse(time.RFC3339Nano, v)
		if err != nil {
			ts, err = time.Parse(time.RFC3339, v)
		}
		if err != nil {
			return domain.Knowledge{}, errors.New("valid_to must be RFC3339 (e.g. 2027-01-01T00:00:00Z)")
		}
		vt := ts.UTC().Format(time.RFC3339Nano)
		k.ValidTo = &vt
	}
	k.Title = title
	k.Summary = summary
	k.Version++
	k.UpdatedAt = domain.Now()

	chunks, err := s.St.GetKnowledgeChunks(ctx, k.ID)
	if err != nil {
		return domain.Knowledge{}, err
	}
	ev, err := s.St.GetEvidenceForKnowledge(ctx, k.ID)
	if err != nil {
		return domain.Knowledge{}, err
	}
	decision := EvaluateQualityGate(k, ev, s.MVP.ConfidencePublish)
	if decision.Passed {
		k.Status = "active"
	} else {
		k.Status = "provisional"
	}
	if err := s.St.UpdateKnowledge(ctx, k, actor); err != nil {
		return domain.Knowledge{}, err
	}
	if len(chunks) > 0 {
		vec64 := s.Embedder.Embed(k.Summary)
		vec := make([]float32, len(vec64))
		for i := range vec64 {
			vec[i] = float32(vec64[i])
		}
		chunks[0].Content = k.Summary
		chunks[0].ContentHash = sha256Hex([]byte(k.Summary))
		chunks[0].Embedding = vec
		if err := s.St.UpdateKnowledgeChunk(ctx, chunks[0]); err != nil {
			return domain.Knowledge{}, err
		}
		if k.Status == "active" {
			if err := s.indexKnowledge(ctx, k, []domain.KnowledgeChunk{chunks[0]}); err != nil {
				return domain.Knowledge{}, err
			}
		}
	}
	if k.Status == "active" {
		if err := s.publishWiki(ctx, k); err != nil {
			return domain.Knowledge{}, err
		}
	} else if err := s.createReviewTicket(ctx, k, decision, actor); err != nil {
		return domain.Knowledge{}, err
	}
	_ = s.audit(ctx, actor, "knowledge_edit", "knowledge", k.ID, k.ACLPolicyID, "allow", fmt.Sprintf("version=%d", k.Version))
	return k, nil
}

// EditWikiContent applies a manual edit to an LLM-Wiki node (title + summary) and
// keeps the linked knowledge item in sync, always writing a new git commit so the
// version chain is preserved.
func (s *Service) EditWikiContent(ctx context.Context, nodeID, title, summary, actor string) (domain.Knowledge, string, error) {
	k, err := s.St.GetKnowledgeByNode(ctx, nodeID)
	if err != nil {
		return domain.Knowledge{}, "", err
	}
	title = strings.TrimSpace(title)
	summary = strings.TrimSpace(summary)
	if title == "" || summary == "" {
		return domain.Knowledge{}, "", errors.New("title and summary are required")
	}
	k.Title = truncateRunes(title, 200)
	k.Summary = truncateRunes(summary, 8000)
	k.Version++
	k.UpdatedAt = domain.Now()
	chunks, err := s.St.GetKnowledgeChunks(ctx, k.ID)
	if err != nil {
		return domain.Knowledge{}, "", err
	}
	ev, err := s.St.GetEvidenceForKnowledge(ctx, k.ID)
	if err != nil {
		return domain.Knowledge{}, "", err
	}
	decision := EvaluateQualityGate(k, ev, s.MVP.ConfidencePublish)
	if decision.Passed {
		k.Status = "active"
	} else {
		k.Status = "provisional"
	}
	commit := ""
	if s.Wiki != nil {
		md := "# " + k.Title + "\n\n" + k.Summary + "\n"
		meta := map[string]string{"knowledge_id": k.ID, "project_id": k.ProjectID, "knowledge_domain": k.KnowledgeDomain, "version": fmt.Sprint(k.Version), "confidence": fmt.Sprintf("%.3f", k.Confidence), "status": k.Status, "created_at": k.CreatedAt}
		h, werr := s.Wiki.Write(k.NodeID, md, meta)
		if werr != nil {
			return domain.Knowledge{}, "", werr
		}
		commit = h
	}
	if err := s.St.UpdateKnowledge(ctx, k, actor); err != nil {
		return domain.Knowledge{}, "", err
	}
	_ = s.St.UpsertWikiSummaryCard(ctx, k)
	if len(chunks) > 0 {
		vec64 := s.Embedder.Embed(k.Summary)
		vec := make([]float32, len(vec64))
		for i := range vec64 {
			vec[i] = float32(vec64[i])
		}
		chunks[0].Content = k.Summary
		chunks[0].ContentHash = sha256Hex([]byte(k.Summary))
		chunks[0].Embedding = vec
		if err := s.St.UpdateKnowledgeChunk(ctx, chunks[0]); err != nil {
			return domain.Knowledge{}, "", err
		}
		if k.Status == "active" {
			_ = s.indexKnowledge(ctx, k, []domain.KnowledgeChunk{chunks[0]})
		}
	}
	if k.Status != "active" {
		_ = s.createReviewTicket(ctx, k, decision, actor)
	}
	_ = s.audit(ctx, actor, "wiki_edit", "knowledge", k.ID, k.ACLPolicyID, "allow", fmt.Sprintf("version=%d commit=%s", k.Version, commit))
	return k, commit, nil
}
