package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/Jarcem/S.E.A.N/internal/domain"
	"github.com/Jarcem/S.E.A.N/internal/store"
)

// WikiHintInput is the request body for POST /api/agent/wiki-hint. It asks for
// non-citable Wiki summary hints, not full retrieval.
type WikiHintInput struct {
	Query           string `json:"query"`
	SessionID       string `json:"session_id"`
	TurnID          string `json:"turn_id"`
	Platform        string `json:"platform"`
	ProjectID       string `json:"project_id,omitempty"`
	KnowledgeDomain string `json:"knowledge_domain,omitempty"`
	Limit           int    `json:"limit,omitempty"`
}

// WikiHintResult is the response of a wiki-hint request.
type WikiHintResult struct {
	HintID   string                `json:"hint_id"`
	Hints    []domain.WikiHintItem `json:"hints"`
	HintText string                `json:"hint_text"`
}

// WikiHint returns a small set of non-citable Wiki summary hints for a prompt.
// It reuses hybrid retrieval (so hints reflect the same authorized knowledge as
// search_knowledge) but never writes a search_event; a separate wiki_hint_event
// records the exposure. No body, evidence, or wiki page content is returned.
func (s *Service) WikiHint(ctx context.Context, in WikiHintInput, aclIDs []string, apiKeyID string) (*WikiHintResult, error) {
	in.Query = strings.TrimSpace(in.Query)
	if in.Query == "" {
		return nil, errors.New("query is required")
	}
	if !s.MVP.WikiHintEnabled {
		return &WikiHintResult{Hints: []domain.WikiHintItem{}, HintText: ""}, nil
	}
	limit := in.Limit
	if limit <= 0 || limit > 5 {
		limit = s.MVP.WikiHintLimit
		if limit <= 0 || limit > 5 {
			limit = 3
		}
	}
	summaryChars := s.MVP.WikiHintSummaryChars
	if summaryChars <= 0 {
		summaryChars = 120
	}

	// Idempotent replay: the same (session_id, turn_id) returns the same hints.
	if in.SessionID != "" && in.TurnID != "" {
		if prev, err := s.St.GetWikiHintEventBySessionTurn(ctx, in.SessionID, in.TurnID); err == nil {
			hints, derr := store.HintsDecode(prev.Hints)
			if derr == nil {
				// The replay cache is keyed by session/turn, not by API key.
				// Re-check every cached knowledge item against the current
				// caller's ACL and scope before returning it.
				hints = s.filterReadableWikiHints(ctx, hints, aclIDs, in.ProjectID, in.KnowledgeDomain, time.Now().UTC())
				return &WikiHintResult{HintID: prev.ID, Hints: hints, HintText: buildWikiHintText(prev.ID, hints)}, nil
			}
		}
	}

	// Hints are cheap and non-activating: disable SNN expansion for determinism.
	off := false
	opts := SearchOptions{ProjectID: in.ProjectID, KnowledgeDomain: in.KnowledgeDomain, SessionID: in.SessionID, APIKeyID: apiKeyID, TopK: limit, IncludeEvidence: false, ActivationEnabled: &off}
	var resp *SearchResponse
	var err error
	if s.Search != nil {
		resp, err = s.searchLanceDB(ctx, in.Query, opts, aclIDs)
	} else {
		resp, err = s.searchEmbedded(ctx, in.Query, opts, aclIDs)
	}
	if err != nil {
		if s.Metrics != nil {
			s.Metrics.IncLabeled("wiki_hint_error_total", map[string]string{})
		}
		return nil, err
	}

	hints := make([]domain.WikiHintItem, 0, len(resp.Results))
	for _, it := range resp.Results {
		if strings.TrimSpace(it.Title) == "" && strings.TrimSpace(it.Summary) == "" {
			continue
		}
		hints = append(hints, domain.WikiHintItem{
			KnowledgeID:     it.KnowledgeID,
			Title:           truncateRunes(it.Title, 200),
			SummaryShort:    truncateRunes(strings.Join(strings.Fields(it.Summary), " "), summaryChars),
			ProjectID:       it.ProjectID,
			KnowledgeDomain: it.KnowledgeDomain,
			Confidence:      it.Confidence,
			UpdatedAt:       "",
		})
	}

	hintID := domain.NewID("hint")
	hintsJSON, _ := json.Marshal(hints)
	event := domain.WikiHintEvent{
		ID:        hintID,
		SessionID: in.SessionID,
		TurnID:    in.TurnID,
		Platform:  in.Platform,
		Query:     truncateRunes(in.Query, 500),
		Hints:     string(hintsJSON),
		HintCount: len(hints),
		CreatedAt: domain.Now(),
	}
	if err := s.St.InsertWikiHintEvent(ctx, event); err != nil {
		// Non-fatal: hint events are best-effort observability.
		_ = err
	}
	if s.Metrics != nil {
		s.Metrics.IncLabeled("wiki_hint_total", map[string]string{})
	}
	acl := ""
	if len(aclIDs) > 0 {
		acl = aclIDs[0]
	}
	_ = s.audit(ctx, "key:"+apiKeyID, "agent_wiki_hint", "wiki_hint", hintID, acl, "allow", fmt.Sprintf("count=%d platform=%s", len(hints), in.Platform))
	return &WikiHintResult{HintID: hintID, Hints: hints, HintText: buildWikiHintText(hintID, hints)}, nil
}

// filterReadableWikiHints drops cached hints whose knowledge is no longer
// readable by the caller. It applies the same governance predicate as a fresh
// search so the session/turn replay cache cannot bypass ACL or scope changes.
func (s *Service) filterReadableWikiHints(ctx context.Context, hints []domain.WikiHintItem, aclIDs []string, projectID, knowledgeDomain string, now time.Time) []domain.WikiHintItem {
	out := make([]domain.WikiHintItem, 0, len(hints))
	for _, h := range hints {
		k, err := s.St.GetKnowledge(ctx, h.KnowledgeID)
		if err != nil || !searchGovernanceAllows(k, aclIDs, projectID, knowledgeDomain, now) {
			continue
		}
		out = append(out, h)
	}
	return out
}

func buildWikiHintText(hintID string, hints []domain.WikiHintItem) string {
	if len(hints) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("<sean-wiki-hints hint_id=\"")
	b.WriteString(hintID)
	b.WriteString("\" count=\"")
	b.WriteString(fmt.Sprint(len(hints)))
	b.WriteString("\">\n")
	b.WriteString("以下仅是 SEAN LLM-Wiki 概要索引给出的「可能相关」提示，不是证据。\n")
	b.WriteString("想查看内容与证据：调用 search_knowledge(query=\"…\", session_id=\"…\")；如不相关请忽略。\n")
	for _, h := range hints {
		b.WriteString("- [")
		b.WriteString(h.KnowledgeID)
		b.WriteString("] 《")
		b.WriteString(h.Title)
		b.WriteString("》 — ")
		b.WriteString(h.SummaryShort)
		if h.KnowledgeDomain != "" {
			b.WriteString("（")
			b.WriteString(h.KnowledgeDomain)
			b.WriteString("；")
			b.WriteString(fmt.Sprintf("%.2f", h.Confidence))
			b.WriteString("）")
		}
		b.WriteString("\n")
	}
	b.WriteString("</sean-wiki-hints>")
	return b.String()
}
