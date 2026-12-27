package service

import (
	"context"
	"encoding/json"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Jarcem/S.E.A.N/internal/domain"
	"github.com/Jarcem/S.E.A.N/internal/llm"
)

func TestCorrectClassification(t *testing.T) {
	ctx := context.Background()
	s, st, acl := testService(t)
	saveActive(t, s, "k_a", "summary", "proj", "delivery", acl)
	c, err := s.CorrectClassification(ctx, "k_a", "proj2", "domain2", "note", "admin")
	if err != nil {
		t.Fatal(err)
	}
	if c.Source != "human" || c.Confidence != 1 || c.ProjectID != "proj2" || c.KnowledgeDomain != "domain2" {
		t.Fatalf("unexpected classification record: %+v", c)
	}
	k, _ := st.GetKnowledge(ctx, "k_a")
	if k.ProjectID != "proj2" || k.KnowledgeDomain != "domain2" {
		t.Fatalf("knowledge not reclassified: %+v", k)
	}
	latest, _ := st.LatestKnowledgeClassification(ctx, "k_a")
	if latest.Source != "human" {
		t.Fatalf("expected human classification, got %+v", latest)
	}
}

func TestReclassifyDisabledWithoutLLM(t *testing.T) {
	ctx := context.Background()
	s, _, _ := testService(t)
	if _, err := s.ReclassifyKnowledge(ctx, "k_x", false, "admin"); err == nil {
		t.Fatal("expected reclassify to fail when LLM is unavailable")
	}
}

// newTaxonomyLLMServer returns a fake OpenAI-compatible endpoint that records
// the latest user payload and replies with a valid classification.
func newTaxonomyLLMServer(t *testing.T) (*httptest.Server, *string) {
	t.Helper()
	last := ""
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var req struct {
			Messages []struct {
				Role    string `json:"role"`
				Content string `json:"content"`
			} `json:"messages"`
		}
		_ = json.Unmarshal(body, &req)
		for _, m := range req.Messages {
			if m.Role == "user" {
				last = m.Content
			}
		}
		reply := `{"project_id":"proj","knowledge_domain":"delivery","confidence":0.95,"reason":"fits delivery taxonomy","is_new_project":false,"is_new_knowledge_domain":false}`
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{{"message": map[string]string{"content": reply}}},
			"usage":   map[string]int{"total_tokens": 12},
		})
	}))
	t.Cleanup(srv.Close)
	return srv, &last
}

func decodeTaxonomyPayload(t *testing.T, raw string) map[string]any {
	t.Helper()
	if strings.TrimSpace(raw) == "" {
		t.Fatal("taxonomy LLM captured no user payload")
	}
	var payload map[string]any
	if err := json.Unmarshal([]byte(raw), &payload); err != nil {
		t.Fatalf("decode taxonomy payload: %v (%s)", err, raw)
	}
	return payload
}

func latestClassificationAudit(t *testing.T, s *Service, knowledgeID string) string {
	t.Helper()
	events, err := s.St.ListAudit(context.Background(), 100, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range events {
		if e.Action == "knowledge_classification_set" && e.ResourceID == knowledgeID {
			return e.Detail
		}
	}
	t.Fatalf("no knowledge_classification_set audit for %s", knowledgeID)
	return ""
}

func TestReclassifyTaxonomyRelatednessWeightMetricAndAudit(t *testing.T) {
	ctx := context.Background()
	s, st, acl := testService(t)
	metrics := &recordingMetrics{}
	s.AttachMetrics(metrics)
	saveActive(t, s, "k_base_rel", "deployment checklist prevents rollback", "proj", "delivery", acl)
	saveActive(t, s, "k_cand_rel", "deployment checklist prevents rollback again", "proj", "delivery", acl)
	if err := st.UpsertActivationEdge(ctx, domain.ActivationEdge{SrcID: "k_base_rel", DstID: "k_cand_rel", EdgeType: "explicit_link", Weight: 0.8, Source: "manual"}); err != nil {
		t.Fatal(err)
	}
	if err := st.SetSetting(ctx, "activation_weight_version", "7"); err != nil {
		t.Fatal(err)
	}
	srv, captured := newTaxonomyLLMServer(t)
	s.LLM = llm.NewClient(llm.Config{APIBase: srv.URL})
	cfg := DefaultTaxonomyReplanConfig()
	cfg.SNNRelatednessEnabled = true
	cfg.SNNRelatednessWeight = 0
	if _, err := s.SaveTaxonomyReplanConfig(ctx, cfg, "admin"); err != nil {
		t.Fatal(err)
	}

	// Weight 0: raw relatedness is computed and observed, but the weighted
	// score sent to the classifier is 0 (no ranking change by default).
	c0, err := s.ReclassifyKnowledge(ctx, "k_cand_rel", false, "admin")
	if err != nil {
		t.Fatalf("reclassify weight 0: %v", err)
	}
	p0 := decodeTaxonomyPayload(t, *captured)
	raw0, _ := p0["snn_relatedness_raw"].(float64)
	weighted0, _ := p0["snn_relatedness"].(float64)
	weightField0, _ := p0["snn_relatedness_weight"].(float64)
	version0, _ := p0["snn_relatedness_version"].(float64)
	if raw0 <= 0 || raw0 > 1 {
		t.Fatalf("raw relatedness = %v, want in (0,1]", raw0)
	}
	if weighted0 != 0 || weightField0 != 0 || version0 != 7 {
		t.Fatalf("weight-0 payload = weighted=%v weight=%v version=%v, want 0/0/7", weighted0, weightField0, version0)
	}
	if pv, _ := p0["snn_relatedness_weight_version"].(float64); pv != 7 {
		t.Fatalf("weight_version alias = %v, want 7", p0["snn_relatedness_weight_version"])
	}
	// Classification reason and audit both carry raw/weighted/weight/version.
	for _, want := range []string{"snn_relatedness raw=", "weighted=0.0000", "weight=0.0000", "version=7", "fits delivery taxonomy"} {
		if !strings.Contains(c0.Reason, want) {
			t.Fatalf("classification reason %q missing %q", c0.Reason, want)
		}
	}
	detail0 := latestClassificationAudit(t, s, "k_cand_rel")
	for _, want := range []string{"snn_relatedness raw=", "weighted=0.0000", "weight=0.0000", "version=7"} {
		if !strings.Contains(detail0, want) {
			t.Fatalf("audit detail %q missing %q", detail0, want)
		}
	}
	vals := metrics.histogramValues("snn_relatedness_score")
	if len(vals) != 1 || math.Abs(vals[0]-raw0) > 1e-9 {
		t.Fatalf("relatedness histogram = %v, want [%v]", vals, raw0)
	}

	// Weight >0: the weighted score is raw*weight, present in payload, reason
	// and audit; one more raw histogram observation is recorded.
	cfg.SNNRelatednessWeight = 0.25
	if _, err := s.SaveTaxonomyReplanConfig(ctx, cfg, "admin"); err != nil {
		t.Fatal(err)
	}
	c1, err := s.ReclassifyKnowledge(ctx, "k_cand_rel", false, "admin")
	if err != nil {
		t.Fatalf("reclassify weighted: %v", err)
	}
	p1 := decodeTaxonomyPayload(t, *captured)
	raw1, _ := p1["snn_relatedness_raw"].(float64)
	weighted1, _ := p1["snn_relatedness"].(float64)
	weightField1, _ := p1["snn_relatedness_weight"].(float64)
	if raw1 <= 0 || weightField1 != 0.25 || math.Abs(weighted1-raw1*0.25) > 1e-9 {
		t.Fatalf("weighted payload = weighted=%v raw=%v weight=%v, want raw*0.25", weighted1, raw1, weightField1)
	}
	if !strings.Contains(c1.Reason, "weight=0.2500") || !strings.Contains(c1.Reason, "version=7") {
		t.Fatalf("weighted classification reason = %q", c1.Reason)
	}
	if detail1 := latestClassificationAudit(t, s, "k_cand_rel"); !strings.Contains(detail1, "weight=0.2500") || !strings.Contains(detail1, "snn_relatedness raw=") {
		t.Fatalf("weighted audit detail = %q", detail1)
	}
	vals = metrics.histogramValues("snn_relatedness_score")
	if len(vals) != 2 || math.Abs(vals[1]-raw1) > 1e-9 {
		t.Fatalf("relatedness histogram after weighted call = %v, want raw %v", vals, raw1)
	}

	// Persisted classification row reflects the same reason/audit trail.
	latest, err := st.LatestKnowledgeClassification(ctx, "k_cand_rel")
	if err != nil {
		t.Fatal(err)
	}
	if latest.Reason != c1.Reason || !strings.Contains(latest.Reason, "snn_relatedness") {
		t.Fatalf("persisted classification reason = %q, want %q", latest.Reason, c1.Reason)
	}
}

func TestReclassifyTaxonomyRelatednessDisabledNoMetric(t *testing.T) {
	ctx := context.Background()
	s, _, acl := testService(t)
	metrics := &recordingMetrics{}
	s.AttachMetrics(metrics)
	saveActive(t, s, "k_base_dis", "deployment checklist prevents rollback", "proj", "delivery", acl)
	saveActive(t, s, "k_cand_dis", "deployment checklist prevents rollback again", "proj", "delivery", acl)
	srv, captured := newTaxonomyLLMServer(t)
	s.LLM = llm.NewClient(llm.Config{APIBase: srv.URL})
	cfg := DefaultTaxonomyReplanConfig()
	cfg.SNNRelatednessEnabled = false
	cfg.SNNRelatednessWeight = 0.5
	if _, err := s.SaveTaxonomyReplanConfig(ctx, cfg, "admin"); err != nil {
		t.Fatal(err)
	}
	c, err := s.ReclassifyKnowledge(ctx, "k_cand_dis", false, "admin")
	if err != nil {
		t.Fatal(err)
	}
	p := decodeTaxonomyPayload(t, *captured)
	if raw, _ := p["snn_relatedness_raw"].(float64); raw != 0 {
		t.Fatalf("disabled raw relatedness = %v, want 0", p["snn_relatedness_raw"])
	}
	if weighted, _ := p["snn_relatedness"].(float64); weighted != 0 {
		t.Fatalf("disabled weighted relatedness = %v, want 0", p["snn_relatedness"])
	}
	if got := metrics.histogramCount("snn_relatedness_score"); got != 0 {
		t.Fatalf("disabled relatedness observations = %d, want 0", got)
	}
	if !strings.Contains(c.Reason, "weighted=0.0000") || !strings.Contains(c.Reason, "weight=0.5000") {
		t.Fatalf("disabled reason = %q", c.Reason)
	}
}
