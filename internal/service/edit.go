package service

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/Jarcem/SEAN/internal/domain"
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

// embedEditedSummary embeds a manually edited summary and rejects empty
// vectors, so an edit can never persist or index a zero-length embedding.
func (s *Service) embedEditedSummary(summary string) ([]float32, error) {
	if s.Embedder == nil {
		return nil, errors.New("embedder unavailable")
	}
	vec64 := s.Embedder.Embed(summary)
	if len(vec64) == 0 {
		return nil, errors.New("embedding returned an empty vector")
	}
	vec := make([]float32, len(vec64))
	for i := range vec64 {
		vec[i] = float32(vec64[i])
	}
	return vec, nil
}

// prepareEditChunk derives the edited first chunk from the updated knowledge.
// It returns (nil, nil) when the knowledge item has no chunks: those items are
// still allowed to take a metadata-only edit. Embedding happens here, before
// any database write, so an empty vector aborts the edit cleanly.
func (s *Service) prepareEditChunk(k domain.Knowledge, chunks []domain.KnowledgeChunk) (*domain.KnowledgeChunk, error) {
	if len(chunks) == 0 {
		return nil, nil
	}
	vec, err := s.embedEditedSummary(k.Summary)
	if err != nil {
		return nil, err
	}
	c := chunks[0]
	c.Content = k.Summary
	c.ContentHash = sha256Hex([]byte(k.Summary))
	c.Embedding = vec
	return &c, nil
}

// persistKnowledgeEdit prepares chunk 0 and then atomically commits the
// knowledge row, its knowledge_version row and (when a chunk exists) chunk 0.
// On any error the database keeps its previous knowledge, version and chunk.
func (s *Service) persistKnowledgeEdit(ctx context.Context, k domain.Knowledge, chunks []domain.KnowledgeChunk, actor string) (*domain.KnowledgeChunk, error) {
	chunk, err := s.prepareEditChunk(k, chunks)
	if err != nil {
		return nil, err
	}
	if err := s.St.UpdateKnowledgeWithChunk(ctx, k, chunk, actor); err != nil {
		return nil, err
	}
	return chunk, nil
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
	// Embed and prepare chunk 0 before the DB transaction so an empty vector
	// aborts the edit without changing knowledge, version or chunk rows.
	s.refreshAuthority(ctx, &k)
	chunk, err := s.persistKnowledgeEdit(ctx, k, chunks, actor)
	if err != nil {
		return domain.Knowledge{}, err
	}
	if chunk != nil && k.Status == "active" {
		if err := s.indexKnowledge(ctx, k, []domain.KnowledgeChunk{*chunk}); err != nil {
			return domain.Knowledge{}, err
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
	// Embed and commit the DB edit before touching git/wiki state: a failed or
	// empty embedding or a rolled-back chunk update must not leave a wiki commit.
	s.refreshAuthority(ctx, &k)
	chunk, err := s.persistKnowledgeEdit(ctx, k, chunks, actor)
	if err != nil {
		return domain.Knowledge{}, "", err
	}
	_ = s.St.UpsertWikiSummaryCard(ctx, k)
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
	if chunk != nil && k.Status == "active" {
		_ = s.indexKnowledge(ctx, k, []domain.KnowledgeChunk{*chunk})
	}
	if k.Status != "active" {
		_ = s.createReviewTicket(ctx, k, decision, actor)
	}
	_ = s.audit(ctx, actor, "wiki_edit", "knowledge", k.ID, k.ACLPolicyID, "allow", fmt.Sprintf("version=%d commit=%s", k.Version, commit))
	return k, commit, nil
}
