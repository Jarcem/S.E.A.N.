package store

import (
	"context"
	"fmt"
	"sort"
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
}

// ExperimentReportData aggregates search_event and search_feedback for one
// experiment/arm within the time window (events with created_at >= since).
// Both "on" and "off" keys are always present; clusters are sorted by key so
// the deterministic bootstrap sees a stable order.
func (s *Store) ExperimentReportData(ctx context.Context, experimentID, since string) (map[string]ExperimentArmData, error) {
	out := make(map[string]ExperimentArmData, 2)
	for _, arm := range []string{"on", "off"} {
		data, err := s.experimentArmData(ctx, experimentID, arm, since)
		if err != nil {
			return nil, fmt.Errorf("experiment %q arm %q: %w", experimentID, arm, err)
		}
		out[arm] = data
	}
	return out, nil
}

func (s *Store) experimentArmData(ctx context.Context, experimentID, arm, since string) (ExperimentArmData, error) {
	var data ExperimentArmData
	if err := s.queryRow(ctx,
		"SELECT COUNT(*),"+
			" COALESCE(SUM(CASE WHEN result_count > 0 THEN 1 ELSE 0 END),0),"+
			" COALESCE(SUM(CASE WHEN activation_only_count > 0 THEN 1 ELSE 0 END),0)"+
			" FROM search_event WHERE experiment_id = ? AND experiment_arm = ? AND created_at >= ?",
		experimentID, arm, since).Scan(&data.SearchesTotal, &data.SearchesWithResults, &data.SearchesWithActivationOnly); err != nil {
		return data, fmt.Errorf("count experiment searches: %w", err)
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
