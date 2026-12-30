package service

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/Jarcem/SEAN/internal/store"
)

// SessionDeleteCounts reports how many rows an explicit session deletion
// removed. Knowledge items are erased through DeleteKnowledge (including their
// Wiki page and any orphaned source document/file) before session artifacts
// are purged.
type SessionDeleteCounts struct {
	Knowledge            int   `json:"knowledge"`
	TurnConclusions      int64 `json:"turn_conclusions"`
	DistillationTasks    int64 `json:"distillation_tasks"`
	SessionState         int64 `json:"session_state"`
	SearchEvents         int64 `json:"search_events"`
	SearchFeedback       int64 `json:"search_feedback"`
	WikiHintEvents       int64 `json:"wiki_hint_events"`
	AgentTurns           int64 `json:"agent_turns"`
	ErrorCitationReviews int64 `json:"error_citation_reviews"`
}

// SessionDeleteResult is the response of DELETE /api/admin/sessions/{id}.
type SessionDeleteResult struct {
	SessionID string              `json:"session_id"`
	Deleted   SessionDeleteCounts `json:"deleted"`
}

// DeleteSession erases every piece of data attributable to one agent session
// (R-05): knowledge items whose source_session_id matches are fully erased
// (search index, residuals, Wiki page, source document/file when last
// reference), then session artifacts (turn_conclusion, distillation_task,
// session_state, search_event + feedback, wiki_hint_event, agent_turn) are
// deleted in one transaction. It is idempotent: deleting an unknown or already
// deleted session returns zero counts, and each call records a session_delete
// audit event.
func (s *Service) DeleteSession(ctx context.Context, sessionID, actor string) (SessionDeleteResult, error) {
	sessionID = strings.TrimSpace(sessionID)
	result := SessionDeleteResult{SessionID: sessionID}
	if sessionID == "" {
		return result, errors.New("session_id is required")
	}
	ids, err := s.St.ListKnowledgeIDsBySourceSession(ctx, sessionID)
	if err != nil {
		return result, err
	}
	for _, id := range ids {
		if err := s.DeleteKnowledge(ctx, id, actor); err != nil {
			if errors.Is(err, store.ErrNotFound) {
				continue
			}
			return result, err
		}
		result.Deleted.Knowledge++
	}
	counts, err := s.St.DeleteSessionArtifacts(ctx, sessionID)
	if err != nil {
		return result, err
	}
	result.Deleted.TurnConclusions = counts.TurnConclusions
	result.Deleted.DistillationTasks = counts.DistillationTasks
	result.Deleted.SessionState = counts.SessionState
	result.Deleted.SearchEvents = counts.SearchEvents
	result.Deleted.SearchFeedback = counts.SearchFeedback
	result.Deleted.WikiHintEvents = counts.WikiHintEvents
	result.Deleted.AgentTurns = counts.AgentTurns
	result.Deleted.ErrorCitationReviews = counts.ErrorCitationReviews
	detail := fmt.Sprintf("knowledge=%d turn_conclusions=%d distillation_tasks=%d session_state=%d search_events=%d search_feedback=%d wiki_hint_events=%d agent_turns=%d error_citation_reviews=%d",
		result.Deleted.Knowledge, result.Deleted.TurnConclusions, result.Deleted.DistillationTasks,
		result.Deleted.SessionState, result.Deleted.SearchEvents, result.Deleted.SearchFeedback,
		result.Deleted.WikiHintEvents, result.Deleted.AgentTurns, result.Deleted.ErrorCitationReviews)
	_ = s.audit(ctx, actor, "session_delete", "session", sessionID, "", "allow", detail)
	return result, nil
}
