package service

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/Jarcem/S.E.A.N/internal/backend"
	"github.com/Jarcem/S.E.A.N/internal/domain"
)

func TestActivationTraceGatingAndHebbianLearning(t *testing.T) {
	ctx := context.Background()
	s, st, acl := testService(t)

	propose := func(title, summary string) string {
		res, err := s.ProposeKnowledge(ctx, ProposeInput{Title: title, Summary: summary, ProjectID: "proj", KnowledgeDomain: "notes", SourceType: "manual", Confidence: 0.99, Evidence: testProposalEvidence()}, "key_test", acl)
		if err != nil {
			t.Fatalf("propose %q: %v", title, err)
		}
		if res.Status != "active" {
			t.Fatalf("propose status = %q, want active", res.Status)
		}
		return res.KnowledgeID
	}
	id1 := propose("Kerberos token rotation", "Rotate Kerberos tokens before expiry to avoid outages.")
	id2 := propose("Banana smoothie recipe", "Blend a banana with yogurt for breakfast.")

	acfg, err := st.GetActivationConfig(ctx, "global", "global")
	if err != nil {
		t.Fatal(err)
	}
	if !acfg.TraceEnabled {
		t.Fatal("trace_enabled should default to true (first-release defaults)")
	}
	acfg.TraceEnabled = false // this test exercises the trace-disabled path
	// Lower the threshold for this small fixture so one explicit link can light
	// a neighbor through the default alpha/edge normalization.
	acfg.Threshold = 0.3
	if err := st.UpdateActivationConfig(ctx, acfg); err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertActivationEdge(ctx, domain.ActivationEdge{SrcID: id1, DstID: id2, EdgeType: "explicit_link", Weight: 0.8, Source: "test"}); err != nil {
		t.Fatal(err)
	}
	s.invalidateActivation()
	// Use a stub LanceDB backend that only returns id1 as a raw hit. id2 can
	// therefore only appear through the activation expansion path.
	s.Search = &stubSearchBackend{hits: []backend.SearchHit{{ID: "chunk-1", KnowledgeID: id1, Text: "kerberos", Score: 0.9, VectorScore: 0.9, BM25Score: 0.5}}}

	// Default search: trace disabled, but activation expansion surfaces id2 via id1.
	resp, err := s.SearchKnowledge(ctx, "kerberos token rotation", SearchOptions{TopK: 5}, []string{acl})
	if err != nil {
		t.Fatal(err)
	}
	if resp.ActivationTraceID != nil {
		t.Fatalf("trace must be nil while trace_enabled is false: %v", *resp.ActivationTraceID)
	}
	var expanded *SearchItem
	for i := range resp.Results {
		if resp.Results[i].KnowledgeID == id2 {
			expanded = &resp.Results[i]
		}
	}
	if expanded == nil {
		t.Fatalf("activation did not surface linked knowledge %s: %+v", id2, resp.Results)
	}
	if expanded.ActivationScore <= 0 || expanded.VectorScore != 0 || expanded.BM25Score != 0 || !expanded.ActivationOnly {
		t.Fatalf("expected activation-only expansion result, got %+v", *expanded)
	}
	if len(resp.Results) != 2 || resp.Results[0].KnowledgeID != id1 {
		t.Fatalf("unexpected expansion result set: %+v", resp.Results)
	}
	traces, err := st.ListActivationTraces(ctx, 10)
	if err != nil || len(traces) != 0 {
		t.Fatalf("expected no trace records by default, got %v, %v", traces, err)
	}

	pending, err := st.ListPendingActivationCooccurrences(ctx, 10)
	if err != nil || len(pending) == 0 {
		t.Fatalf("expected pending cooccurrence from two-result search: %+v, %v", pending, err)
	}
	summary, err := s.RunActivationMaintenance(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if summary["learned"] == 0 {
		t.Fatalf("expected learned edge, summary=%v", summary)
	}
	edges, err := st.ListActivationEdges(ctx)
	if err != nil {
		t.Fatal(err)
	}
	implicitForward := false
	implicitBackward := false
	for _, e := range edges {
		if e.EdgeType != "implicit_cooccur" || e.Weight < 0.25 {
			continue
		}
		if e.SrcID == id1 && e.DstID == id2 {
			implicitForward = true
		}
		if e.SrcID == id2 && e.DstID == id1 {
			implicitBackward = true
		}
	}
	if !implicitForward || !implicitBackward {
		t.Fatalf("expected symmetric implicit_cooccur edges at >=0.25: %+v", edges)
	}

	// One explicit trace request creates one trace with path/duration/weight version.
	truth := true
	resp2, err := s.SearchKnowledge(ctx, "kerberos token rotation", SearchOptions{TopK: 5, TraceEnabled: &truth}, []string{acl})
	if err != nil {
		t.Fatal(err)
	}
	if resp2.ActivationTraceID == nil {
		t.Fatal("expected activation trace id when requested")
	}
	traces, err = st.ListActivationTraces(ctx, 10)
	if err != nil || len(traces) != 1 {
		t.Fatalf("expected one trace, got %v %v", traces, err)
	}
	var steps []struct {
		From  string  `json:"from"`
		To    string  `json:"to"`
		Type  string  `json:"edge_type"`
		After float64 `json:"after"`
	}
	if err := json.Unmarshal([]byte(traces[0].Path), &steps); err != nil {
		t.Fatalf("trace path is not JSON: %q (%v)", traces[0].Path, err)
	}
	if len(steps) == 0 || steps[0].From != id1 || steps[0].To != id2 || steps[0].After <= 0 {
		t.Fatalf("unexpected trace path: %+v", steps)
	}
	if traces[0].WeightVersion <= 0 {
		t.Fatalf("expected positive weight version, got %d", traces[0].WeightVersion)
	}
	if traces[0].DurationMS < 0 {
		t.Fatalf("negative duration: %d", traces[0].DurationMS)
	}

	// Drain the co-occurrence from the traced search before testing decay.
	if _, err := s.RunActivationMaintenance(ctx); err != nil {
		t.Fatal(err)
	}
	edges, err = st.ListActivationEdges(ctx)
	if err != nil {
		t.Fatal(err)
	}
	beforeWeight := 0.0
	for _, e := range edges {
		if e.EdgeType == "implicit_cooccur" && e.SrcID == id1 && e.DstID == id2 {
			beforeWeight = e.Weight
			e.UpdatedAt = "2020-01-01T00:00:00Z"
			if err := st.UpsertActivationEdge(ctx, e); err != nil {
				t.Fatal(err)
			}
			break
		}
	}
	if beforeWeight <= 0 {
		t.Fatal("implicit edge missing before decay")
	}
	summary2, err := s.RunActivationMaintenance(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if summary2["decayed"] == 0 {
		t.Fatalf("expected decayed edge, summary=%v", summary2)
	}
	edges, _ = st.ListActivationEdges(ctx)
	foundDecayed := false
	for _, e := range edges {
		if e.EdgeType == "implicit_cooccur" && e.SrcID == id1 && e.DstID == id2 {
			foundDecayed = true
			want := beforeWeight * 0.8
			if e.Weight > want+0.0001 || e.Weight < want-0.0001 {
				t.Fatalf("decayed weight = %v, want %v", e.Weight, want)
			}
		}
	}
	if !foundDecayed {
		t.Fatal("implicit edge missing after decay")
	}
}

func TestActivationCacheTTLExpires(t *testing.T) {
	ctx := context.Background()
	s, _, _ := testService(t)
	old := activationCacheTTL
	activationCacheTTL = 20 * time.Millisecond
	defer func() { activationCacheTTL = old }()

	if _, err := s.activationGraph(ctx); err != nil {
		t.Fatal(err)
	}
	time.Sleep(40 * time.Millisecond)
	if _, ok := s.acache.get(); ok {
		t.Fatal("cache should expire after TTL")
	}
	if _, err := s.activationGraph(ctx); err != nil {
		t.Fatal(err)
	}
	s.acache.mu.Lock()
	fresh := s.acache.ready && s.acache.expiresAt.After(time.Now())
	s.acache.mu.Unlock()
	if !fresh {
		t.Fatal("activationGraph should reload and refresh the cache")
	}
}

type stubSearchBackend struct {
	hits []backend.SearchHit
}

func (s *stubSearchBackend) Index(ctx context.Context, chunks []backend.IndexChunk) error { return nil }
func (s *stubSearchBackend) Search(ctx context.Context, query backend.SearchQuery) ([]backend.SearchHit, error) {
	return s.hits, nil
}
func (s *stubSearchBackend) DeleteKnowledge(ctx context.Context, ids []string) error { return nil }
func (s *stubSearchBackend) Health(ctx context.Context) error                        { return nil }
