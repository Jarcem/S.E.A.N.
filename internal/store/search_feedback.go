package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/Jarcem/SEAN/internal/domain"
)

// InsertSearchEvent records one search_knowledge response for later feedback.
func (s *Store) InsertSearchEvent(ctx context.Context, ev domain.SearchEvent) error {
	if ev.ID == "" {
		ev.ID = domain.NewID("srch")
	}
	_, err := s.exec(ctx, "INSERT INTO search_event(id,session_id,api_key_id,project_id,knowledge_domain,experiment_id,experiment_arm,assignment_source,hint_id,contract_version,entry_source,activation_enabled,result_count,activation_only_count,results,created_at) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)",
		ev.ID, ev.SessionID, ev.APIKeyID, ev.ProjectID, ev.KnowledgeDomain, ev.ExperimentID, ev.ExperimentArm, ev.AssignmentSource, ev.HintID, ev.ContractVersion, ev.EntrySource, boolInt(ev.ActivationEnabled), ev.ResultCount, ev.ActivationOnlyCount, ev.Results, ev.CreatedAt)
	if err != nil {
		return fmt.Errorf("insert search event: %w", err)
	}
	return nil
}

// GetSearchEvent loads a stored search event by its search_id.
func (s *Store) GetSearchEvent(ctx context.Context, id string) (domain.SearchEvent, error) {
	var ev domain.SearchEvent
	var enabled int
	err := s.queryRow(ctx, "SELECT id,session_id,api_key_id,project_id,knowledge_domain,experiment_id,experiment_arm,assignment_source,hint_id,contract_version,entry_source,activation_enabled,result_count,activation_only_count,results,created_at FROM search_event WHERE id = ?", id).
		Scan(&ev.ID, &ev.SessionID, &ev.APIKeyID, &ev.ProjectID, &ev.KnowledgeDomain, &ev.ExperimentID, &ev.ExperimentArm, &ev.AssignmentSource, &ev.HintID, &ev.ContractVersion, &ev.EntrySource, &enabled, &ev.ResultCount, &ev.ActivationOnlyCount, &ev.Results, &ev.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return ev, ErrNotFound
	}
	if err != nil {
		return ev, err
	}
	ev.ActivationEnabled = enabled == 1
	return ev, nil
}

// GetSearchFeedback loads the feedback row for one (search_id, knowledge_id)
// item. It returns ErrNotFound when the item has no feedback or when a legacy
// row predates per-item feedback persistence.
func (s *Store) GetSearchFeedback(ctx context.Context, searchID, knowledgeID string) (domain.SearchFeedback, error) {
	var f domain.SearchFeedback
	var activationOnly int
	err := s.queryRow(ctx, "SELECT id,search_id,knowledge_id,verdict,task_outcome,activation_only,note,actor,created_at,updated_at FROM search_feedback WHERE search_id = ? AND knowledge_id = ?", searchID, knowledgeID).
		Scan(&f.ID, &f.SearchID, &f.KnowledgeID, &f.Verdict, &f.TaskOutcome, &activationOnly, &f.Note, &f.Actor, &f.CreatedAt, &f.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return f, ErrNotFound
	}
	if err != nil {
		return f, err
	}
	f.ActivationOnly = activationOnly == 1
	return f, nil
}

// ReplaceSearchFeedback replaces the complete feedback set for one search.
// Every returned knowledge item must be represented; callers fill omitted
// items as unused before calling. This makes repeated submissions idempotent.
func (s *Store) ReplaceSearchFeedback(ctx context.Context, searchID string, rows []domain.SearchFeedback) error {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, s.q("DELETE FROM search_feedback WHERE search_id = ?"), searchID); err != nil {
		return fmt.Errorf("delete old feedback: %w", err)
	}
	const insert = "INSERT INTO search_feedback(id,search_id,knowledge_id,verdict,task_outcome,activation_only,note,actor,created_at,updated_at) VALUES(?,?,?,?,?,?,?,?,?,?)"
	for _, f := range rows {
		if f.ID == "" {
			f.ID = domain.NewID("sf")
		}
		if _, err := tx.ExecContext(ctx, s.q(insert), f.ID, f.SearchID, f.KnowledgeID, f.Verdict, f.TaskOutcome, boolInt(f.ActivationOnly), f.Note, f.Actor, f.CreatedAt, f.UpdatedAt); err != nil {
			return fmt.Errorf("insert feedback: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit feedback: %w", err)
	}
	return nil
}

// SearchFeedbackAggregate aggregates feedback only for searches whose event was
// created at/after since. A search with feedback has one feedback row per
// returned item, so counts are item-level and task outcomes are search-level.
func (s *Store) SearchFeedbackAggregate(ctx context.Context, since string) (domain.SearchFeedbackAggregate, error) {
	return s.searchFeedbackAggregate(ctx, since, nil)
}

// SearchFeedbackAggregateByActivation splits the same aggregate into on/off
// activation arms so A/B adoption can be compared directly.
func (s *Store) SearchFeedbackAggregateByActivation(ctx context.Context, since string) (map[string]domain.SearchFeedbackAggregate, error) {
	on, err := s.searchFeedbackAggregate(ctx, since, ptrBool(true))
	if err != nil {
		return nil, err
	}
	off, err := s.searchFeedbackAggregate(ctx, since, ptrBool(false))
	if err != nil {
		return nil, err
	}
	return map[string]domain.SearchFeedbackAggregate{"on": on, "off": off}, nil
}

func ptrBool(b bool) *bool { return &b }

func (s *Store) searchFeedbackAggregate(ctx context.Context, since string, arm *bool) (domain.SearchFeedbackAggregate, error) {
	agg := domain.SearchFeedbackAggregate{TaskOutcomes: map[string]int{}}
	filter := ""
	args := []any{since}
	if arm != nil {
		filter = " AND activation_enabled = ?"
		args = append(args, boolInt(*arm))
	}
	if err := s.queryRow(ctx, "SELECT COUNT(*) FROM search_event WHERE created_at >= ?"+filter, args...).Scan(&agg.SearchesTotal); err != nil {
		return agg, fmt.Errorf("count search events: %w", err)
	}
	// activation_only_exposure_rate denominator/numerator (SNN-V design §2):
	// searches with activation enabled and at least one returned item, and
	// those among them that surfaced at least one activation-only item.
	if err := s.queryRow(ctx, "SELECT COALESCE(SUM(CASE WHEN activation_enabled = 1 AND result_count > 0 THEN 1 ELSE 0 END),0), COALESCE(SUM(CASE WHEN activation_enabled = 1 AND result_count > 0 AND activation_only_count > 0 THEN 1 ELSE 0 END),0) FROM search_event WHERE created_at >= ?"+filter, args...).Scan(&agg.ActivationEligible, &agg.ActivationExposed); err != nil {
		return agg, fmt.Errorf("count activation exposure: %w", err)
	}
	if err := s.queryRow(ctx, "SELECT COUNT(DISTINCT sf.search_id) FROM search_feedback sf JOIN search_event e ON e.id = sf.search_id WHERE e.created_at >= ?"+filter, args...).Scan(&agg.FeedbackSearches); err != nil {
		return agg, fmt.Errorf("count feedback searches: %w", err)
	}
	aggQuery := "SELECT COUNT(*)," +
		" COALESCE(SUM(CASE WHEN sf.verdict = 'adopted' THEN 1 ELSE 0 END),0)," +
		" COALESCE(SUM(CASE WHEN sf.verdict = 'rejected' THEN 1 ELSE 0 END),0)," +
		" COALESCE(SUM(CASE WHEN sf.verdict = 'unused' THEN 1 ELSE 0 END),0)," +
		" COALESCE(SUM(CASE WHEN sf.activation_only = 1 THEN 1 ELSE 0 END),0)," +
		" COALESCE(SUM(CASE WHEN sf.activation_only = 1 AND sf.verdict = 'adopted' THEN 1 ELSE 0 END),0)," +
		" COALESCE(SUM(CASE WHEN sf.activation_only = 1 AND sf.verdict = 'rejected' THEN 1 ELSE 0 END),0)," +
		" COALESCE(SUM(CASE WHEN sf.activation_only = 1 AND sf.verdict = 'unused' THEN 1 ELSE 0 END),0)" +
		" FROM search_feedback sf JOIN search_event e ON e.id = sf.search_id WHERE e.created_at >= ?" + filter
	if err := s.queryRow(ctx, aggQuery, args...).Scan(&agg.ReturnedItems, &agg.Adopted, &agg.Rejected, &agg.Unused, &agg.ActivationOnlyItems, &agg.ActivationOnlyAdopted, &agg.ActivationOnlyRejected, &agg.ActivationOnlyUnused); err != nil {
		return agg, fmt.Errorf("aggregate feedback: %w", err)
	}
	rows, err := s.query(ctx, "SELECT sf.task_outcome, COUNT(DISTINCT sf.search_id) FROM search_feedback sf JOIN search_event e ON e.id = sf.search_id WHERE e.created_at >= ?"+filter+" GROUP BY sf.task_outcome", args...)
	if err != nil {
		return agg, fmt.Errorf("aggregate task outcomes: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var outcome string
		var n int
		if err := rows.Scan(&outcome, &n); err != nil {
			return agg, err
		}
		agg.TaskOutcomes[outcome] = n
	}
	if err := rows.Err(); err != nil {
		return agg, err
	}
	if agg.ReturnedItems > 0 && agg.Adopted+agg.Rejected+agg.Unused != agg.ReturnedItems {
		return agg, fmt.Errorf("inconsistent feedback aggregate: returned=%d adopted+rejected+unused=%d", agg.ReturnedItems, agg.Adopted+agg.Rejected+agg.Unused)
	}
	return agg, nil
}
