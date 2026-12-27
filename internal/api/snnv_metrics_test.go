package api

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Jarcem/S.E.A.N/internal/domain"
	"github.com/Jarcem/S.E.A.N/internal/service"
)

func TestSNNVMetricsExposedOnMetricsEndpoint(t *testing.T) {
	srv, st, acl, adminKey := testAPIServer(t)
	srv.Svc.AttachMetrics(srv.Metrics)
	// Keep the probe proposal immediately active (same deterministic setup used
	// by service tests): no observation window / merge window.
	srv.Svc.MVP.ObservationHours = 0
	srv.Svc.MVP.MergeWindowSec = 0
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	ctx := context.Background()
	if _, err := srv.Svc.ProposeKnowledge(ctx, service.ProposeInput{
		Title: "SNN metric probe", Summary: "SNN metric probe knowledge for activation metrics.",
		ProjectID: "proj", KnowledgeDomain: "notes", SourceType: "manual", Confidence: 0.99,
		Evidence: []service.ProposeEvidence{{EvidenceType: "manual", RefPath: "test:metrics", Quote: "explicit test evidence"}},
	}, "key_metrics", acl); err != nil {
		t.Fatal(err)
	}
	on := true
	if _, err := srv.Svc.ProposeKnowledge(ctx, service.ProposeInput{
		Title: "SNN metric probe", Summary: "SNN metric probe knowledge for activation metrics.",
		ProjectID: "proj", KnowledgeDomain: "notes", SourceType: "manual", Confidence: 0.99,
		Evidence: []service.ProposeEvidence{{EvidenceType: "manual", RefPath: "test:metrics", Quote: "explicit test evidence"}},
	}, "key_metrics", acl); err != nil {
		t.Fatal(err)
	}
	if _, err := srv.Svc.SearchKnowledge(ctx, "snn metric probe", service.SearchOptions{TopK: 5, APIKeyID: "key_metrics", SessionID: "sess-metrics", ActivationEnabled: &on}, []string{acl}); err != nil {
		t.Fatalf("search: %v", err)
	}
	// Event with an activation-only returned item so feedback metrics exercise
	// both activation_only label values.
	if err := st.InsertSearchEvent(ctx, domain.SearchEvent{
		ID: "srch-api-metrics", SessionID: "sess-metrics", ActivationEnabled: true, ResultCount: 2,
		ActivationOnlyCount: 1, Results: `[{"knowledge_id":"k1"},{"knowledge_id":"k2","activation_only":true}]`, CreatedAt: domain.Now(),
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := srv.Svc.SubmitSearchFeedback(ctx, service.SearchFeedbackInput{
		SearchID: "srch-api-metrics", TaskOutcome: "success",
		Items: []service.SearchFeedbackItemInput{
			{KnowledgeID: "k1", Verdict: "adopted"},
			{KnowledgeID: "k2", Verdict: "adopted"},
		},
	}, "", "test"); err != nil {
		t.Fatalf("feedback: %v", err)
	}

	req, _ := http.NewRequest("GET", ts.URL+"/metrics", nil)
	req.Header.Set("Authorization", "Bearer "+adminKey)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("metrics = %d: %s", resp.StatusCode, body)
	}
	rendered := string(body)
	for _, want := range []string{
		`sean_search_requests_total{activation="on"} 1`,
		`sean_search_activation_only_items_count{} 1`,
		`sean_activation_lit_nodes_count{} 1`,
		`sean_activation_propagation_duration_ms_count{} 1`,
		`sean_activation_propagation_duration_ms_bucket{le="+Inf"} 1`,
		`sean_search_feedback_total{activation_only="true",verdict="adopted"} 1`,
		`sean_search_feedback_total{activation_only="false",verdict="adopted"} 1`,
	} {
		if !strings.Contains(rendered, want+"\n") {
			t.Fatalf("metrics missing %q:\n%s", want, rendered)
		}
	}
}
