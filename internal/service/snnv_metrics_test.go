package service

import (
	"context"
	"sync"
	"testing"
)

type recordedMetric struct {
	name   string
	labels map[string]string
	value  float64
}

type recordingMetrics struct {
	mu         sync.Mutex
	labeled    []recordedMetric
	histograms []recordedMetric
	gauges     map[string]int64
}

func (m *recordingMetrics) IncLabeled(name string, labels map[string]string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.labeled = append(m.labeled, recordedMetric{name: name, labels: copyLabels(labels), value: 1})
}

func (m *recordingMetrics) ObserveHistogram(name string, labels map[string]string, ms float64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.histograms = append(m.histograms, recordedMetric{name: name, labels: copyLabels(labels), value: ms})
}

func (m *recordingMetrics) SetGauge(name string, v int64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.gauges == nil {
		m.gauges = map[string]int64{}
	}
	m.gauges[name] = v
}

func copyLabels(in map[string]string) map[string]string {
	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

func (m *recordingMetrics) labeledCount(name string, labels map[string]string) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	n := 0
	for _, e := range m.labeled {
		if e.name != name || len(e.labels) != len(labels) {
			continue
		}
		match := true
		for k, v := range labels {
			if e.labels[k] != v {
				match = false
				break
			}
		}
		if match {
			n++
		}
	}
	return n
}

func (m *recordingMetrics) histogramCount(name string) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	n := 0
	for _, e := range m.histograms {
		if e.name == name {
			n++
		}
	}
	return n
}

func (m *recordingMetrics) histogramValues(name string) []float64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]float64, 0)
	for _, e := range m.histograms {
		if e.name == name {
			out = append(out, e.value)
		}
	}
	return out
}

func TestSearchRecordsActivationPropagationAndRequestMetrics(t *testing.T) {
	ctx := context.Background()
	s, _, acl := testService(t)
	metrics := &recordingMetrics{}
	s.AttachMetrics(metrics)
	if _, err := s.ProposeKnowledge(ctx, ProposeInput{
		Title: "Propagation metric probe", Summary: "Knowledge used to verify SNN-V search and activation metrics are recorded.",
		ProjectID: "proj", KnowledgeDomain: "notes", SourceType: "manual", Confidence: 0.99,
		Evidence: testProposalEvidence(),
	}, "key_test", acl); err != nil {
		t.Fatal(err)
	}
	on := true
	// TraceEnabled is left nil and the activation config's trace flag is false,
	// so propagation duration must still be observed in the non-trace branch.
	if _, err := s.SearchKnowledge(ctx, "SNN-V search activation metrics recorded", SearchOptions{TopK: 5, APIKeyID: "key_test", SessionID: "sess-on", ActivationEnabled: &on}, []string{acl}); err != nil {
		t.Fatalf("on search: %v", err)
	}
	if got := metrics.labeledCount("search_requests_total", map[string]string{"activation": "on"}); got != 1 {
		t.Fatalf("search_requests_total{activation=on} = %d, want 1", got)
	}
	if got := metrics.histogramCount("search_activation_only_items"); got != 1 {
		t.Fatalf("search_activation_only_items observations = %d, want 1", got)
	}
	if got := metrics.histogramCount("activation_lit_nodes"); got != 1 {
		t.Fatalf("activation_lit_nodes observations = %d, want 1", got)
	}
	propVals := metrics.histogramValues("activation_propagation_duration_ms")
	if len(propVals) != 1 {
		t.Fatalf("activation_propagation_duration_ms observations = %d, want 1", len(propVals))
	}
	if propVals[0] < 0 {
		t.Fatalf("propagation duration = %v, want >= 0", propVals[0])
	}

	off := false
	if _, err := s.SearchKnowledge(ctx, "SNN-V search activation metrics recorded", SearchOptions{TopK: 5, APIKeyID: "key_test", SessionID: "sess-off", ActivationEnabled: &off}, []string{acl}); err != nil {
		t.Fatalf("off search: %v", err)
	}
	if got := metrics.labeledCount("search_requests_total", map[string]string{"activation": "off"}); got != 1 {
		t.Fatalf("search_requests_total{activation=off} = %d, want 1", got)
	}
	// Off searches do not run propagation and must not observe the propagation
	// histogram again.
	if got := metrics.histogramCount("activation_propagation_duration_ms"); got != 1 {
		t.Fatalf("activation_propagation_duration_ms observations after off search = %d, want 1", got)
	}
}

func TestSearchFeedbackRecordsVerdictAndActivationOnlyMetrics(t *testing.T) {
	ctx := context.Background()
	s, st, _ := testService(t)
	metrics := &recordingMetrics{}
	s.AttachMetrics(metrics)
	if err := st.InsertSearchEvent(ctx, domainSearchEventForMetrics()); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SubmitSearchFeedback(ctx, SearchFeedbackInput{
		SearchID: "srch-metrics-1", TaskOutcome: "success",
		Items: []SearchFeedbackItemInput{
			{KnowledgeID: "k1", Verdict: "adopted"},
			{KnowledgeID: "k2", Verdict: "adopted"},
		},
	}, "", "key_test"); err != nil {
		t.Fatalf("SubmitSearchFeedback: %v", err)
	}
	checks := []struct {
		labels map[string]string
		want   int
	}{
		{map[string]string{"verdict": "adopted", "activation_only": "false"}, 1},
		{map[string]string{"verdict": "adopted", "activation_only": "true"}, 1},
		{map[string]string{"verdict": "unused", "activation_only": "false"}, 0},
		{map[string]string{"verdict": "unused", "activation_only": "true"}, 0},
	}
	for _, c := range checks {
		if got := metrics.labeledCount("search_feedback_total", c.labels); got != c.want {
			t.Fatalf("search_feedback_total%v = %d, want %d", c.labels, got, c.want)
		}
	}
	// Re-submitting replaces feedback state (k2 omitted -> unused) and records
	// new feedback events: rejected/false +1 and unused/true +1.
	if _, err := s.SubmitSearchFeedback(ctx, SearchFeedbackInput{
		SearchID: "srch-metrics-1", TaskOutcome: "partial",
		Items: []SearchFeedbackItemInput{{KnowledgeID: "k1", Verdict: "rejected"}},
	}, "", "key_test"); err != nil {
		t.Fatalf("second SubmitSearchFeedback: %v", err)
	}
	if got := metrics.labeledCount("search_feedback_total", map[string]string{"verdict": "rejected", "activation_only": "false"}); got != 1 {
		t.Fatalf("rejected/false = %d, want 1", got)
	}
	if got := metrics.labeledCount("search_feedback_total", map[string]string{"verdict": "unused", "activation_only": "true"}); got != 1 {
		t.Fatalf("unused/true = %d, want 1", got)
	}
}
