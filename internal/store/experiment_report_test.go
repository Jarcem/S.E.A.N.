package store

import (
	"context"
	"reflect"
	"testing"
	"time"

	"github.com/Jarcem/S.E.A.N/internal/domain"
)

func seedExperimentEvent(t *testing.T, s *Store, id, exp, arm, session string, resultCount, aoCount int, createdAt string, feedback []domain.SearchFeedback) {
	t.Helper()
	ctx := context.Background()
	if err := s.InsertSearchEvent(ctx, domain.SearchEvent{
		ID: id, SessionID: session, APIKeyID: "key", ExperimentID: exp, ExperimentArm: arm,
		AssignmentSource: "hash", ActivationEnabled: arm == "on",
		ResultCount: resultCount, ActivationOnlyCount: aoCount,
		Results: "[]", CreatedAt: createdAt,
	}); err != nil {
		t.Fatalf("insert event %s: %v", id, err)
	}
	if len(feedback) > 0 {
		for i := range feedback {
			feedback[i].SearchID = id
			if feedback[i].TaskOutcome == "" {
				feedback[i].TaskOutcome = "success"
			}
			if feedback[i].CreatedAt == "" {
				feedback[i].CreatedAt = domain.Now()
			}
			if feedback[i].UpdatedAt == "" {
				feedback[i].UpdatedAt = domain.Now()
			}
		}
		if err := s.ReplaceSearchFeedback(ctx, id, feedback); err != nil {
			t.Fatalf("insert feedback %s: %v", id, err)
		}
	}
}

func TestExperimentReportDataAggregatesByExperimentArm(t *testing.T) {
	ctx := context.Background()
	s := testStore(t)
	now := time.Now().UTC()
	nowStr := now.Format(time.RFC3339Nano)
	oldStr := now.Add(-45 * 24 * time.Hour).Format(time.RFC3339Nano)

	seedExperimentEvent(t, s, "e-on-1", "exp1", "on", "s1", 3, 1, nowStr, []domain.SearchFeedback{
		{KnowledgeID: "k1", Verdict: "adopted"},
		{KnowledgeID: "k2", Verdict: "unused"},
	})
	seedExperimentEvent(t, s, "e-on-2", "exp1", "on", "s1", 2, 0, nowStr, []domain.SearchFeedback{
		{KnowledgeID: "k3", Verdict: "adopted"},
		{KnowledgeID: "k4", Verdict: "rejected"},
	})
	seedExperimentEvent(t, s, "e-on-3", "exp1", "on", "", 1, 0, nowStr, []domain.SearchFeedback{
		{KnowledgeID: "k8", Verdict: "adopted"},
	})
	seedExperimentEvent(t, s, "e-off-1", "exp1", "off", "s2", 3, 0, nowStr, []domain.SearchFeedback{
		{KnowledgeID: "k5", Verdict: "adopted"},
		{KnowledgeID: "k6", Verdict: "unused"},
		{KnowledgeID: "k7", Verdict: "unused"},
	})
	seedExperimentEvent(t, s, "e-off-2", "exp1", "off", "s3", 2, 0, nowStr, nil)
	// Old event and another experiment must be excluded by the window/filter.
	seedExperimentEvent(t, s, "e-old", "exp1", "on", "s-old", 1, 1, oldStr, []domain.SearchFeedback{
		{KnowledgeID: "k-old", Verdict: "adopted"},
	})
	seedExperimentEvent(t, s, "e-other", "exp2", "on", "s-other", 1, 0, nowStr, []domain.SearchFeedback{
		{KnowledgeID: "k-other", Verdict: "adopted"},
	})

	since := now.Add(-30 * 24 * time.Hour).Format(time.RFC3339Nano)
	got, err := s.ExperimentReportData(ctx, "exp1", since)
	if err != nil {
		t.Fatalf("ExperimentReportData: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("arms = %d, want 2", len(got))
	}
	on := got["on"]
	if on.SearchesTotal != 3 || on.SearchesWithResults != 3 || on.SearchesWithActivationOnly != 1 {
		t.Fatalf("on searches = %+v", on)
	}
	if on.SearchesWithFeedback != 3 || on.Returned != 5 || on.Adopted != 3 || on.Rejected != 1 || on.Unused != 1 {
		t.Fatalf("on feedback = %+v", on)
	}
	wantOnClusters := []ExperimentCluster{
		{Key: "search:e-on-3", Searches: 1, Returned: 1, Adopted: 1},
		{Key: "session:s1", Searches: 2, Returned: 4, Adopted: 2},
	}
	if !reflect.DeepEqual(on.Clusters, wantOnClusters) {
		t.Fatalf("on clusters = %+v, want %+v", on.Clusters, wantOnClusters)
	}
	off := got["off"]
	if off.SearchesTotal != 2 || off.SearchesWithResults != 2 || off.SearchesWithActivationOnly != 0 {
		t.Fatalf("off searches = %+v", off)
	}
	if off.SearchesWithFeedback != 1 || off.Returned != 3 || off.Adopted != 1 || off.Rejected != 0 || off.Unused != 2 {
		t.Fatalf("off feedback = %+v", off)
	}
	wantOffClusters := []ExperimentCluster{{Key: "session:s2", Searches: 1, Returned: 3, Adopted: 1}}
	if !reflect.DeepEqual(off.Clusters, wantOffClusters) {
		t.Fatalf("off clusters = %+v, want %+v", off.Clusters, wantOffClusters)
	}
}

func TestExperimentReportDataEmptyExperiment(t *testing.T) {
	ctx := context.Background()
	s := testStore(t)
	since := time.Now().UTC().Add(-30 * 24 * time.Hour).Format(time.RFC3339Nano)
	got, err := s.ExperimentReportData(ctx, "no-such-exp", since)
	if err != nil {
		t.Fatalf("ExperimentReportData: %v", err)
	}
	for _, arm := range []string{"on", "off"} {
		d := got[arm]
		if d.SearchesTotal != 0 || d.SearchesWithFeedback != 0 || d.Returned != 0 || len(d.Clusters) != 0 {
			t.Fatalf("%s arm not empty: %+v", arm, d)
		}
	}
}
