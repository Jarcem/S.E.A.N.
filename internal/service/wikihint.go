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

// Errors returned when an optional search hint_id is invalid. Transport
// handlers map them to a 400 validation error (MCP returns a tool error).
var (
	ErrHintNotFound        = errors.New("hint_id not found")
	ErrHintSessionMismatch = errors.New("hint_id does not belong to the search session")
)

// validateSearchHint verifies an optional hint_id supplied with a search. A
// hint must exist in wiki_hint_event; when the hint event records a session_id,
// the search session must match it. Searches without a hint_id skip validation.
func (s *Service) validateSearchHint(ctx context.Context, hintID, sessionID string) error {
	hintID = strings.TrimSpace(hintID)
	if hintID == "" {
		return nil
	}
	sessionID = strings.TrimSpace(sessionID)
	ev, err := s.St.GetWikiHintEvent(ctx, hintID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return fmt.Errorf("%w: %s", ErrHintNotFound, hintID)
		}
		return err
	}
	if ev.SessionID != "" && ev.SessionID != sessionID {
		return fmt.Errorf("%w: hint session does not match search session", ErrHintSessionMismatch)
	}
	return nil
}

// WikiHintResult is the response of a wiki-hint request.
type WikiHintResult struct {
	HintID   string                `json:"hint_id"`
	Hints    []domain.WikiHintItem `json:"hints"`
	HintText string                `json:"hint_text"`
	// SelfReinforcement reports the R-11 guard mode that filtered this hint
	// response: off, applied or degraded (no session id, active-only fail-safe).
	SelfReinforcement string `json:"self_reinforcement,omitempty"`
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

	now := time.Now().UTC()
	preserveExisting := false
	// Idempotent replay: the same (session_id, turn_id) returns the same hint
	// id and hints to the caller/scope that can still see the cached exposure.
	// Cached hints are never returned verbatim: each is rebuilt from the
	// current authoritative knowledge record so edits and redactions are
	// reflected. If the current caller cannot read every cached hint (or the
	// cache cannot be decoded), replay is abandoned in favour of a fresh,
	// correctly-scoped search below.
	if in.SessionID != "" && in.TurnID != "" {
		if prev, err := s.St.GetWikiHintEventBySessionTurn(ctx, in.SessionID, in.TurnID); err == nil {
			if cached, derr := store.HintsDecode(prev.Hints); derr == nil {
				if hints, readable := s.rebuildWikiHints(ctx, cached, aclIDs, in.ProjectID, in.KnowledgeDomain, summaryChars, now); readable {
					return &WikiHintResult{HintID: prev.ID, Hints: hints, HintText: buildWikiHintText(prev.ID, hints), SelfReinforcement: s.selfReinforcementMarkerFor(ctx, in.ProjectID, in.KnowledgeDomain, in.SessionID)}, nil
				}
				// An existing exposure belongs to a caller/scope that could
				// see all cached items. Keep it intact so that owner's replay
				// remains idempotent, and give this caller its own fresh hint
				// id without rewriting the cache with another scope's hints.
				preserveExisting = true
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
		hints = append(hints, newWikiHintItem(it.KnowledgeID, it.Title, it.Summary, it.ProjectID, it.KnowledgeDomain, it.Confidence, summaryChars))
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
	if !preserveExisting {
		if err := s.St.InsertWikiHintEvent(ctx, event); err != nil {
			// Non-fatal: hint events are best-effort observability.
			_ = err
		}
	}
	if s.Metrics != nil {
		s.Metrics.IncLabeled("wiki_hint_total", map[string]string{})
	}
	acl := ""
	if len(aclIDs) > 0 {
		acl = aclIDs[0]
	}
	_ = s.audit(ctx, "key:"+apiKeyID, "agent_wiki_hint", "wiki_hint", hintID, acl, "allow", fmt.Sprintf("count=%d platform=%s", len(hints), in.Platform))
	marker := resp.SelfReinforcement
	if marker == "" {
		marker = s.selfReinforcementMarkerFor(ctx, in.ProjectID, in.KnowledgeDomain, in.SessionID)
	}
	return &WikiHintResult{HintID: hintID, Hints: hints, HintText: buildWikiHintText(hintID, hints), SelfReinforcement: marker}, nil
}

// rebuildWikiHints rebuilds cached hints from current authoritative knowledge
// records and reports whether the current caller can see every cached item.
// It applies the same governance predicate as a fresh search (ACL, status,
// validity, project/domain) so replay reflects redactions/edits and cannot
// bypass ACL or scope changes. Missing or unreadable items make the whole
// cached exposure unusable for this caller; callers must not receive partial
// cached results or another caller's hint id.
func (s *Service) rebuildWikiHints(ctx context.Context, cached []domain.WikiHintItem, aclIDs []string, projectID, knowledgeDomain string, summaryChars int, now time.Time) ([]domain.WikiHintItem, bool) {
	out := make([]domain.WikiHintItem, 0, len(cached))
	for _, h := range cached {
		k, err := s.St.GetKnowledge(ctx, h.KnowledgeID)
		if err != nil || !searchGovernanceAllows(k, aclIDs, projectID, knowledgeDomain, "", now) {
			return nil, false
		}
		if strings.TrimSpace(k.Title) == "" && strings.TrimSpace(k.Summary) == "" {
			continue
		}
		out = append(out, newWikiHintItem(k.ID, k.Title, k.Summary, k.ProjectID, k.KnowledgeDomain, k.Confidence, summaryChars))
	}
	return out, true
}

// newWikiHintItem builds one non-citable hint payload. It is shared by fresh
// responses and cache replay so a rebuilt replay matches a fresh hint exactly.
func newWikiHintItem(knowledgeID, title, summary, projectID, knowledgeDomain string, confidence float64, summaryChars int) domain.WikiHintItem {
	return domain.WikiHintItem{
		KnowledgeID:     knowledgeID,
		Title:           truncateRunes(title, 200),
		SummaryShort:    truncateRunes(strings.Join(strings.Fields(summary), " "), summaryChars),
		ProjectID:       projectID,
		KnowledgeDomain: knowledgeDomain,
		Confidence:      confidence,
		UpdatedAt:       "",
	}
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
