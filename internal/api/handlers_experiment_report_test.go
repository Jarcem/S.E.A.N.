package api

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Jarcem/S.E.A.N/internal/domain"
	"github.com/Jarcem/S.E.A.N/internal/service"
	"github.com/Jarcem/S.E.A.N/internal/store"
)

func seedAPIExperimentSearch(t *testing.T, st *store.Store, id, expID, arm, session string, resultCount, aoCount int, verdicts []string, createdAt string) {
	t.Helper()
	ctx := context.Background()
	if createdAt == "" {
		createdAt = domain.Now()
	}
	if err := st.InsertSearchEvent(ctx, domain.SearchEvent{
		ID: id, SessionID: session, APIKeyID: "key", ExperimentID: expID, ExperimentArm: arm,
		AssignmentSource: "hash", ActivationEnabled: arm == "on",
		ResultCount: resultCount, ActivationOnlyCount: aoCount, Results: "[]", CreatedAt: createdAt,
	}); err != nil {
		t.Fatalf("insert search event %s: %v", id, err)
	}
	if len(verdicts) == 0 {
		return
	}
	now := domain.Now()
	rows := make([]domain.SearchFeedback, 0, len(verdicts))
	for i, v := range verdicts {
		rows = append(rows, domain.SearchFeedback{
			SearchID: id, KnowledgeID: id + "-k" + string(rune('a'+i)), Verdict: v, TaskOutcome: "success",
			Actor: "key", CreatedAt: now, UpdatedAt: now,
		})
	}
	if err := st.ReplaceSearchFeedback(ctx, id, rows); err != nil {
		t.Fatalf("replace feedback %s: %v", id, err)
	}
}

func httpGetWithToken(t *testing.T, url, token string) (*http.Response, []byte) {
	t.Helper()
	req, err := http.NewRequest("GET", url, nil)
	if err != nil {
		t.Fatal(err)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	return resp, body
}

func createAPIKeyForTest(t *testing.T, baseURL, adminKey, name, role, aclID string, scopes []string) string {
	t.Helper()
	resp, body := postJSON(t, http.DefaultClient, baseURL+"/api/admin/api-keys", adminKey, map[string]any{
		"name": name, "role": role, "acl_policy_id": aclID, "scopes": scopes,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create key %s = %d: %s", name, resp.StatusCode, body)
	}
	var out struct {
		APIKey string `json:"api_key"`
	}
	if err := json.Unmarshal(body, &out); err != nil || out.APIKey == "" {
		t.Fatalf("decode key %s: %v (%s)", name, err, body)
	}
	return out.APIKey
}

func TestExperimentReportEndpoint(t *testing.T) {
	srv, st, aclID, adminKey := testAPIServer(t)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	exp := "exp-http"
	seedAPIExperimentSearch(t, st, "on-1", exp, "on", "on-s", 2, 1, []string{"adopted", "unused"}, "")
	seedAPIExperimentSearch(t, st, "on-2", exp, "on", "on-s", 1, 1, []string{"adopted"}, "")
	seedAPIExperimentSearch(t, st, "off-1", exp, "off", "off-s", 2, 0, []string{"adopted", "rejected"}, "")
	seedAPIExperimentSearch(t, st, "off-2", exp, "off", "off-s", 1, 0, []string{"unused"}, "")

	resp, body := httpGetWithToken(t, ts.URL+"/api/admin/experiments/report?experiment_id="+exp+"&days=30", adminKey)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("report = %d: %s", resp.StatusCode, body)
	}
	var rep service.ExperimentReport
	if err := json.Unmarshal(body, &rep); err != nil {
		t.Fatalf("decode report: %v (%s)", err, body)
	}
	if rep.ExperimentID != exp || rep.WindowDays != 30 {
		t.Fatalf("header = %+v", rep)
	}
	on := rep.Arms["on"]
	// on: 2 searches / 2 sessions, both with AO exposure and feedback.
	if on.SearchesTotal != 2 || on.SearchesWithActivationOnly != 2 || on.SearchesWithFeedback != 2 {
		t.Fatalf("on searches = %+v", on)
	}
	if on.ActivationOnlyExposureRate == nil || *on.ActivationOnlyExposureRate != 1 {
		t.Fatalf("on exposure = %v", on.ActivationOnlyExposureRate)
	}
	if on.FeedbackCoverageRate == nil || *on.FeedbackCoverageRate != 1 {
		t.Fatalf("on coverage = %v", on.FeedbackCoverageRate)
	}
	if on.Returned != 3 || on.Adopted != 2 || on.Unused != 1 || on.Rejected != 0 {
		t.Fatalf("on counts = %+v", on)
	}
	if on.AdoptionRate == nil || *on.AdoptionRate != 2.0/3.0 {
		t.Fatalf("on adoption = %v", on.AdoptionRate)
	}
	off := rep.Arms["off"]
	if off.SearchesTotal != 2 || off.SearchesWithFeedback != 2 || off.Returned != 3 || off.Adopted != 1 {
		t.Fatalf("off = %+v", off)
	}
	if off.AdoptionRate == nil || *off.AdoptionRate != 1.0/3.0 {
		t.Fatalf("off adoption = %v", off.AdoptionRate)
	}
	if rep.IncrementalAdoptionLift == nil || *rep.IncrementalAdoptionLift < 0.33 || *rep.IncrementalAdoptionLift > 0.34 {
		t.Fatalf("lift = %v, want ~1/3", rep.IncrementalAdoptionLift)
	}
	if rep.IncrementalAdoptionLiftCI95 == nil || rep.Bootstrap.Resamples != service.ExperimentReportBootstrapResamples || rep.Bootstrap.ValidResamples != service.ExperimentReportBootstrapResamples {
		t.Fatalf("bootstrap = %+v ci=%+v", rep.Bootstrap, rep.IncrementalAdoptionLiftCI95)
	}
	if rep.SampleSufficiency.MinFeedbackSearchesPerArm != 50 || rep.SampleSufficiency.Sufficient {
		t.Fatalf("sample sufficiency = %+v", rep.SampleSufficiency)
	}
	joinedWarnings := strings.Join(rep.Warnings, " | ")
	if len(rep.Warnings) != 2 || !strings.Contains(joinedWarnings, "insufficient_sample") || !strings.Contains(joinedWarnings, "duration_insufficient") {
		t.Fatalf("warnings = %v", rep.Warnings)
	}
	if !rep.RandomizationValid || rep.OutOfScopeCount != 0 || rep.DurationSufficient {
		t.Fatalf("validation flags = randomization=%v out_of_scope=%d duration_sufficient=%v", rep.RandomizationValid, rep.OutOfScopeCount, rep.DurationSufficient)
	}

	// Unknown experiment: empty arms, null rates, both warnings, HTTP 200.
	resp, body = httpGetWithToken(t, ts.URL+"/api/admin/experiments/report?experiment_id=no-such-exp&days=30", adminKey)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("unknown experiment report = %d: %s", resp.StatusCode, body)
	}
	if !strings.Contains(string(body), `"adoption_rate":null`) || !strings.Contains(string(body), `"feedback_coverage_rate":null`) {
		t.Fatalf("unknown experiment should emit null rates: %s", body)
	}
	var emptyRep service.ExperimentReport
	if err := json.Unmarshal(body, &emptyRep); err != nil {
		t.Fatal(err)
	}
	if emptyRep.IncrementalAdoptionLift != nil || emptyRep.IncrementalAdoptionLiftCI95 != nil {
		t.Fatalf("empty experiment lift = %v ci=%+v", emptyRep.IncrementalAdoptionLift, emptyRep.IncrementalAdoptionLiftCI95)
	}
	joined := strings.Join(emptyRep.Warnings, " | ")
	if !strings.Contains(joined, "no_exposure") || !strings.Contains(joined, "insufficient_sample") || !strings.Contains(joined, "duration_insufficient") {
		t.Fatalf("empty experiment warnings = %v", emptyRep.Warnings)
	}

	// Missing experiment_id with no configured experiment -> 400.
	resp, body = httpGetWithToken(t, ts.URL+"/api/admin/experiments/report", adminKey)
	if resp.StatusCode != http.StatusBadRequest || !strings.Contains(string(body), "experiment_id is required") {
		t.Fatalf("missing experiment_id = %d: %s", resp.StatusCode, body)
	}
	// Invalid days -> 400.
	resp, body = httpGetWithToken(t, ts.URL+"/api/admin/experiments/report?experiment_id=x&days=abc", adminKey)
	if resp.StatusCode != http.StatusBadRequest || !strings.Contains(string(body), "days must be an integer") {
		t.Fatalf("bad days = %d: %s", resp.StatusCode, body)
	}
	// Omitted experiment_id falls back to the configured experiment id.
	if _, err := srv.Svc.SaveSearchExperiment(context.Background(), service.SearchExperiment{ID: "exp-default", Enabled: false, Ratio: 0.5, Salt: "s"}, "admin"); err != nil {
		t.Fatal(err)
	}
	resp, body = httpGetWithToken(t, ts.URL+"/api/admin/experiments/report?days=0", adminKey)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("default experiment report = %d: %s", resp.StatusCode, body)
	}
	var defaultRep service.ExperimentReport
	if err := json.Unmarshal(body, &defaultRep); err != nil {
		t.Fatal(err)
	}
	if defaultRep.ExperimentID != "exp-default" || defaultRep.WindowDays != 30 {
		t.Fatalf("default report = %+v", defaultRep)
	}

	// Authorization: no key -> 401; non-admin -> 403; narrow admin scope -> 403;
	// knowledge/* admin read scope -> 200.
	resp, body = httpGetWithToken(t, ts.URL+"/api/admin/experiments/report?experiment_id="+exp, "")
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("no auth report = %d: %s", resp.StatusCode, body)
	}
	agentKey := createAPIKeyForTest(t, ts.URL, adminKey, "agent-report", "rd-agent", aclID, []string{"*"})
	resp, body = httpGetWithToken(t, ts.URL+"/api/admin/experiments/report?experiment_id="+exp, agentKey)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("agent report = %d: %s", resp.StatusCode, body)
	}
	narrowAdmin := createAPIKeyForTest(t, ts.URL, adminKey, "narrow-admin-report", "admin", aclID, []string{"config/*"})
	resp, body = httpGetWithToken(t, ts.URL+"/api/admin/experiments/report?experiment_id="+exp, narrowAdmin)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("narrow admin report = %d: %s", resp.StatusCode, body)
	}
	readAdmin := createAPIKeyForTest(t, ts.URL, adminKey, "read-admin-report", "admin", aclID, []string{"knowledge:read"})
	resp, body = httpGetWithToken(t, ts.URL+"/api/admin/experiments/report?experiment_id="+exp, readAdmin)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("knowledge read admin report = %d: %s", resp.StatusCode, body)
	}
}
