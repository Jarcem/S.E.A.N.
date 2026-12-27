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

func TestExperimentReportDataValidationInputs(t *testing.T) {
	ctx := context.Background()
	s := testStore(t)
	now := time.Now().UTC()
	first := now.Add(-2 * 24 * time.Hour).Format(time.RFC3339Nano)
	last := now.Add(-1 * time.Hour).Format(time.RFC3339Nano)
	insert := func(id, expID, arm, source, project, domainName, createdAt string) {
		t.Helper()
		if err := s.InsertSearchEvent(ctx, domain.SearchEvent{
			ID: id, SessionID: "s-" + id, APIKeyID: "key", ExperimentID: expID, ExperimentArm: arm,
			AssignmentSource: source, ProjectID: project, KnowledgeDomain: domainName,
			ResultCount: 1, Results: "[]", CreatedAt: createdAt,
		}); err != nil {
			t.Fatalf("insert event %s: %v", id, err)
		}
	}
	insert("on-first", "exp-val", "on", "hash", "proj-a", "delivery", first)
	insert("on-manual", "exp-val", "on", "manual", "proj-b", "delivery", last)
	insert("off-empty", "exp-val", "off", "", "proj-a", "other-domain", last)
	insert("other-exp", "exp-other", "on", "eval", "proj-z", "other-domain", first) // ignored

	since := now.Add(-30 * 24 * time.Hour).Format(time.RFC3339Nano)
	got, err := s.ExperimentReportData(ctx, "exp-val", since, ExperimentScope{Type: "project", ID: "proj-a"})
	if err != nil {
		t.Fatal(err)
	}
	on := got["on"]
	if on.AssignmentSources["hash"] != 1 || on.AssignmentSources["manual"] != 1 || on.AssignmentSources["empty"] != 0 || on.AssignmentSources["eval"] != 0 {
		t.Fatalf("on assignment sources = %v", on.AssignmentSources)
	}
	if on.OutOfScope != 1 {
		t.Fatalf("on out_of_scope = %d, want 1 (manual event in proj-b)", on.OutOfScope)
	}
	if on.FirstEventAt != first || on.LastEventAt != last {
		t.Fatalf("on event range = %q..%q, want %q..%q", on.FirstEventAt, on.LastEventAt, first, last)
	}
	off := got["off"]
	if off.AssignmentSources["empty"] != 1 || off.OutOfScope != 0 {
		t.Fatalf("off validation = sources=%v out_of_scope=%d", off.AssignmentSources, off.OutOfScope)
	}
	// Domain scope counts knowledge_domain mismatches, not project mismatches.
	gotDomain, err := s.ExperimentReportData(ctx, "exp-val", since, ExperimentScope{Type: "knowledge_domain", ID: "delivery"})
	if err != nil {
		t.Fatal(err)
	}
	if gotDomain["on"].OutOfScope != 0 || gotDomain["off"].OutOfScope != 1 {
		t.Fatalf("domain scope mismatch = on:%d off:%d, want 0/1", gotDomain["on"].OutOfScope, gotDomain["off"].OutOfScope)
	}
	// Empty scope keeps every event in scope.
	gotNoScope, err := s.ExperimentReportData(ctx, "exp-val", since)
	if err != nil {
		t.Fatal(err)
	}
	if gotNoScope["on"].OutOfScope != 0 || gotNoScope["off"].OutOfScope != 0 {
		t.Fatalf("no-scope out_of_scope = %d/%d, want 0/0", gotNoScope["on"].OutOfScope, gotNoScope["off"].OutOfScope)
	}
}
