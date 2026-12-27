package store

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"
)

// ExperimentCluster is the per-session aggregation unit used by the
// session-clustered bootstrap for an online A/B experiment. Searches with an
// empty session_id become their own cluster keyed by search_id, because they
// have no shared session to cluster on.
type ExperimentCluster struct {
	Key      string
	Searches int
	Returned int
	Adopted  int
}

// ExperimentScope is the optional configured experiment scope used to validate
// observed search events. Type is "project" or "knowledge_domain"; an empty
// Type/ID means no scope check.
type ExperimentScope struct {
	Type string
	ID   string
}

// ExperimentArmData is the raw per-arm aggregate for GET
// /api/admin/experiments/report. Rates and outputs are derived in the service
// layer so empty denominators stay explicit (null, never 0).
type ExperimentArmData struct {
	SearchesTotal              int
	SearchesWithResults        int
	SearchesWithActivationOnly int
	SearchesWithFeedback       int
	Returned                   int
	Adopted                    int
	Rejected                   int
	Unused                     int
	Clusters                   []ExperimentCluster

	// Validation inputs: per-arm assignment_source counts (hash/manual/eval/
	// empty plus "other" when encountered), observed event timestamp bounds
	// and the number of events outside the configured experiment scope.
	AssignmentSources map[string]int
	FirstEventAt      string
	LastEventAt       string
	OutOfScope        int
}

// ExperimentReportData aggregates search_event and search_feedback for one
// experiment/arm within the time window (events with created_at >= since).
// Both "on" and "off" keys are always present; clusters are sorted by key so
// the deterministic bootstrap sees a stable order.
func (s *Store) ExperimentReportData(ctx context.Context, experimentID, since string, scope ...ExperimentScope) (map[string]ExperimentArmData, error) {
	var sc ExperimentScope
	if len(scope) > 0 {
		sc = scope[0]
	}
	out := make(map[string]ExperimentArmData, 2)
	for _, arm := range []string{"on", "off"} {
		data, err := s.experimentArmData(ctx, experimentID, arm, since, sc)
		if err != nil {
			return nil, fmt.Errorf("experiment %q arm %q: %w", experimentID, arm, err)
		}
		out[arm] = data
	}
	return out, nil
}

// assignmentSourceBucket maps a stored assignment_source to the report buckets
// hash/manual/eval/empty (empty means missing), with any other non-empty value
// collected under "other" so randomization validation still sees it.
func assignmentSourceBucket(raw string) string {
	v := strings.ToLower(strings.TrimSpace(raw))
	switch v {
	case "hash", "manual", "eval":
		return v
	case "":
		return "empty"
	default:
		return "other"
	}
}

func experimentEventOutOfScope(scope ExperimentScope, projectID, knowledgeDomain string) bool {
	switch scope.Type {
	case "project":
		return scope.ID != "" && projectID != scope.ID
	case "knowledge_domain":
		return scope.ID != "" && knowledgeDomain != scope.ID
	default:
		return false
	}
}

func (s *Store) experimentArmData(ctx context.Context, experimentID, arm, since string, scope ExperimentScope) (ExperimentArmData, error) {
	data := ExperimentArmData{AssignmentSources: map[string]int{"hash": 0, "manual": 0, "eval": 0, "empty": 0}}
	if err := s.queryRow(ctx,
		"SELECT COUNT(*),"+
			" COALESCE(SUM(CASE WHEN result_count > 0 THEN 1 ELSE 0 END),0),"+
			" COALESCE(SUM(CASE WHEN activation_only_count > 0 THEN 1 ELSE 0 END),0)"+
			" FROM search_event WHERE experiment_id = ? AND experiment_arm = ? AND created_at >= ?",
		experimentID, arm, since).Scan(&data.SearchesTotal, &data.SearchesWithResults, &data.SearchesWithActivationOnly); err != nil {
		return data, fmt.Errorf("count experiment searches: %w", err)
	}
	// Assignment-source counts, observed first/last event timestamps and
	// configured-scope mismatches are computed from the same per-event rows.
	eventRows, err := s.query(ctx,
		"SELECT assignment_source,project_id,knowledge_domain,created_at FROM search_event"+
			" WHERE experiment_id = ? AND experiment_arm = ? AND created_at >= ?",
		experimentID, arm, since)
	if err != nil {
		return data, fmt.Errorf("list experiment events for validation: %w", err)
	}
	var firstAt, lastAt time.Time
	for eventRows.Next() {
		var source, projectID, knowledgeDomain, createdAt string
		if err := eventRows.Scan(&source, &projectID, &knowledgeDomain, &createdAt); err != nil {
			eventRows.Close()
			return data, fmt.Errorf("scan experiment event for validation: %w", err)
		}
		data.AssignmentSources[assignmentSourceBucket(source)]++
		if experimentEventOutOfScope(scope, projectID, knowledgeDomain) {
			data.OutOfScope++
		}
		t, perr := parseUsageTime(createdAt)
		if perr != nil {
			eventRows.Close()
			return data, fmt.Errorf("parse experiment event created_at %q: %w", createdAt, perr)
		}
		if firstAt.IsZero() || t.Before(firstAt) {
			firstAt = t
		}
		if lastAt.IsZero() || t.After(lastAt) {
			lastAt = t
		}
	}
	if err := eventRows.Err(); err != nil {
		eventRows.Close()
		return data, fmt.Errorf("iterate experiment events for validation: %w", err)
	}
	eventRows.Close()
	if !firstAt.IsZero() {
		data.FirstEventAt = firstAt.UTC().Format(time.RFC3339Nano)
		data.LastEventAt = lastAt.UTC().Format(time.RFC3339Nano)
	}
	if err := s.queryRow(ctx,
		"SELECT COUNT(DISTINCT sf.search_id),"+
			" COALESCE(SUM(CASE WHEN sf.verdict = 'adopted' THEN 1 ELSE 0 END),0),"+
			" COALESCE(SUM(CASE WHEN sf.verdict = 'rejected' THEN 1 ELSE 0 END),0),"+
			" COALESCE(SUM(CASE WHEN sf.verdict = 'unused' THEN 1 ELSE 0 END),0),"+
			" COUNT(*)"+
			" FROM search_feedback sf JOIN search_event e ON e.id = sf.search_id"+
			" WHERE e.experiment_id = ? AND e.experiment_arm = ? AND e.created_at >= ?",
		experimentID, arm, since).Scan(&data.SearchesWithFeedback, &data.Adopted, &data.Rejected, &data.Unused, &data.Returned); err != nil {
		return data, fmt.Errorf("aggregate experiment feedback: %w", err)
	}
	if data.Returned > 0 && data.Adopted+data.Rejected+data.Unused != data.Returned {
		return data, fmt.Errorf("inconsistent feedback aggregate: returned=%d adopted+rejected+unused=%d", data.Returned, data.Adopted+data.Rejected+data.Unused)
	}
	rows, err := s.query(ctx,
		"SELECT e.session_id, e.id,"+
			" COALESCE(SUM(CASE WHEN sf.verdict = 'adopted' THEN 1 ELSE 0 END),0),"+
			" COUNT(*)"+
			" FROM search_event e JOIN search_feedback sf ON sf.search_id = e.id"+
			" WHERE e.experiment_id = ? AND e.experiment_arm = ? AND e.created_at >= ?"+
			" GROUP BY e.session_id, e.id ORDER BY e.session_id, e.id",
		experimentID, arm, since)
	if err != nil {
		return data, fmt.Errorf("query experiment feedback clusters: %w", err)
	}
	defer rows.Close()
	byKey := map[string]*ExperimentCluster{}
	for rows.Next() {
		var sessionID, searchID string
		var adopted, returned int
		if err := rows.Scan(&sessionID, &searchID, &adopted, &returned); err != nil {
			return data, fmt.Errorf("scan experiment feedback cluster: %w", err)
		}
		key := "search:" + searchID
		if sessionID != "" {
			key = "session:" + sessionID
		}
		cluster, ok := byKey[key]
		if !ok {
			cluster = &ExperimentCluster{Key: key}
			byKey[key] = cluster
		}
		cluster.Searches++
		cluster.Returned += returned
		cluster.Adopted += adopted
	}
	if err := rows.Err(); err != nil {
		return data, fmt.Errorf("iterate experiment feedback clusters: %w", err)
	}
	keys := make([]string, 0, len(byKey))
	for k := range byKey {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	data.Clusters = make([]ExperimentCluster, 0, len(keys))
	for _, k := range keys {
		data.Clusters = append(data.Clusters, *byKey[k])
	}
	return data, nil
}
