package api

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"testing"

	"github.com/Jarcem/S.E.A.N/internal/domain"
	"github.com/Jarcem/S.E.A.N/internal/service"
)

func decodeActivationFeedbackConfig(t *testing.T, body []byte) service.ActivationFeedbackConfig {
	t.Helper()
	var out service.ActivationFeedbackConfig
	if err := json.Unmarshal(body, &out); err != nil {
		t.Fatalf("decode activation feedback config: %v (%s)", err, body)
	}
	return out
}

func TestActivationFeedbackConfigAPIAndScopes(t *testing.T) {
	f := newACLIsolationFixture(t)

	// Defaults are readable via the admin config read scope.
	resp, body := adminScopedRequest(t, http.DefaultClient, "GET", f.ts.URL+"/api/config/activation-feedback", f.adminKey, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET config = %d: %s", resp.StatusCode, body)
	}
	cfg := decodeActivationFeedbackConfig(t, body)
	want := service.DefaultActivationFeedbackConfig()
	if cfg != want {
		t.Fatalf("default config via API = %+v, want %+v", cfg, want)
	}

	// Invalid values are rejected with 400 and do not persist.
	bad := want
	bad.WindowDays = 0
	resp, body = adminScopedRequest(t, http.DefaultClient, "POST", f.ts.URL+"/api/config/activation-feedback", f.adminKey, bad)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("POST invalid config = %d: %s, want 400", resp.StatusCode, body)
	}

	// Valid update persists and audits config_change.
	updated := want
	updated.Enabled = true
	updated.WindowDays = 45
	updated.DeltaPos = 0.2
	resp, body = adminScopedRequest(t, http.DefaultClient, "POST", f.ts.URL+"/api/config/activation-feedback", f.adminKey, updated)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST valid config = %d: %s", resp.StatusCode, body)
	}
	if got := decodeActivationFeedbackConfig(t, body); !got.Enabled || got.WindowDays != 45 || got.DeltaPos != 0.2 {
		t.Fatalf("POST response config = %+v", got)
	}
	resp, body = adminScopedRequest(t, http.DefaultClient, "GET", f.ts.URL+"/api/config/activation-feedback", f.adminKey, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET updated config = %d: %s", resp.StatusCode, body)
	}
	if got := decodeActivationFeedbackConfig(t, body); !got.Enabled || got.WindowDays != 45 {
		t.Fatalf("persisted config = %+v", got)
	}
	events, err := f.st.ListAudit(context.Background(), 100, 0)
	if err != nil {
		t.Fatal(err)
	}
	foundAudit := false
	for _, e := range events {
		if e.Action == "config_change" && e.ResourceType == "activation_feedback_config" {
			foundAudit = true
		}
	}
	if !foundAudit {
		t.Fatal("config_change audit for activation_feedback_config was not written")
	}

	// Scope gates: config:read can GET but not POST; config can POST but not GET.
	readKey := createScopedAdminKey(t, f, "snnv-config-read", []string{"config:read"})
	writeKey := createScopedAdminKey(t, f, "snnv-config-write", []string{"config"})
	resp, body = adminScopedRequest(t, http.DefaultClient, "GET", f.ts.URL+"/api/config/activation-feedback", readKey, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("config:read GET = %d: %s", resp.StatusCode, body)
	}
	resp, body = adminScopedRequest(t, http.DefaultClient, "POST", f.ts.URL+"/api/config/activation-feedback", readKey, want)
	requireForbiddenE4031(t, "config:read POST activation-feedback", resp, body)
	resp, body = adminScopedRequest(t, http.DefaultClient, "POST", f.ts.URL+"/api/config/activation-feedback", writeKey, want)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("config POST = %d: %s", resp.StatusCode, body)
	}
	resp, body = adminScopedRequest(t, http.DefaultClient, "GET", f.ts.URL+"/api/config/activation-feedback", writeKey, nil)
	requireForbiddenE4031(t, "config GET activation-feedback", resp, body)

	// Non-admin agents are denied.
	resp, body = adminScopedRequest(t, http.DefaultClient, "GET", f.ts.URL+"/api/config/activation-feedback", f.keyA, nil)
	requireForbiddenE4031(t, "rd-agent GET activation-feedback", resp, body)
}

func TestManualLinksAPIAndScope(t *testing.T) {
	f := newACLIsolationFixture(t)
	f.seedKnowledge(t, "kn_link_a1", f.aclA, "Link one", "link one content")
	f.seedKnowledge(t, "kn_link_a2", f.aclA, "Link two", "link two content")
	f.seedKnowledge(t, "kn_link_a3", f.aclA, "Link three", "link three content")
	f.seedKnowledge(t, "kn_link_b1", f.aclB, "Other ACL", "other acl content")

	// Create a manual link (201) and verify it is symmetric/source=manual.
	resp, body := adminScopedRequest(t, http.DefaultClient, "POST", f.ts.URL+"/api/admin/knowledge/kn_link_a1/links", f.adminKey, map[string]any{"target_id": "kn_link_a2", "reason": "same topic"})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("POST manual link = %d: %s", resp.StatusCode, body)
	}
	var linkRes service.ManualLinkResult
	if err := json.Unmarshal(body, &linkRes); err != nil {
		t.Fatalf("decode link result: %v (%s)", err, body)
	}
	if !linkRes.Created || linkRes.Source != "manual" || linkRes.Weight != 0.8 || linkRes.TargetID != "kn_link_a2" {
		t.Fatalf("link result = %+v", linkRes)
	}
	edges, err := f.st.ListActivationEdges(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	forward, backward := false, false
	for _, e := range edges {
		if e.EdgeType != "explicit_link" || e.Source != "manual" || e.Weight != 0.8 {
			continue
		}
		if e.SrcID == "kn_link_a1" && e.DstID == "kn_link_a2" {
			forward = true
		}
		if e.SrcID == "kn_link_a2" && e.DstID == "kn_link_a1" {
			backward = true
		}
	}
	if !forward || !backward {
		t.Fatalf("manual link not symmetric: forward=%v backward=%v", forward, backward)
	}

	// Repeating the link is idempotent (200, created=false).
	resp, body = adminScopedRequest(t, http.DefaultClient, "POST", f.ts.URL+"/api/admin/knowledge/kn_link_a1/links", f.adminKey, map[string]any{"target_id": "kn_link_a2", "reason": "again"})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("repeat POST manual link = %d: %s", resp.StatusCode, body)
	}
	if err := json.Unmarshal(body, &linkRes); err != nil || linkRes.Created {
		t.Fatalf("repeat link result = %+v, %v", linkRes, err)
	}

	// GET links lists the manual link.
	resp, body = adminScopedRequest(t, http.DefaultClient, "GET", f.ts.URL+"/api/admin/knowledge/kn_link_a1/links", f.adminKey, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET links = %d: %s", resp.StatusCode, body)
	}
	var listOut struct {
		KnowledgeID string                  `json:"knowledge_id"`
		Count       int                     `json:"count"`
		Links       []service.KnowledgeLink `json:"links"`
	}
	if err := json.Unmarshal(body, &listOut); err != nil {
		t.Fatalf("decode links: %v (%s)", err, body)
	}
	if listOut.KnowledgeID != "kn_link_a1" || listOut.Count != 1 || len(listOut.Links) != 1 {
		t.Fatalf("links response = %+v", listOut)
	}
	if listOut.Links[0].TargetID != "kn_link_a2" || !listOut.Links[0].Manual || listOut.Links[0].Source != "manual" {
		t.Fatalf("link entry = %+v", listOut.Links[0])
	}

	// Cross-ACL, self and missing-target links are rejected.
	resp, body = adminScopedRequest(t, http.DefaultClient, "POST", f.ts.URL+"/api/admin/knowledge/kn_link_a1/links", f.adminKey, map[string]any{"target_id": "kn_link_b1", "reason": "cross"})
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("cross-ACL link = %d: %s, want 403", resp.StatusCode, body)
	}
	resp, body = adminScopedRequest(t, http.DefaultClient, "POST", f.ts.URL+"/api/admin/knowledge/kn_link_a1/links", f.adminKey, map[string]any{"target_id": "kn_link_a1", "reason": "self"})
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("self link = %d: %s, want 400", resp.StatusCode, body)
	}
	resp, body = adminScopedRequest(t, http.DefaultClient, "POST", f.ts.URL+"/api/admin/knowledge/kn_link_a1/links", f.adminKey, map[string]any{"target_id": "kn_missing", "reason": "missing"})
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("missing target link = %d: %s, want 404", resp.StatusCode, body)
	}

	// Scope: publish may POST/DELETE but not GET; read may GET but not POST.
	publishKey := createScopedAdminKey(t, f, "snnv-link-publish", []string{"knowledge:publish"})
	readKey := createScopedAdminKey(t, f, "snnv-link-read", []string{"knowledge:read"})
	resp, body = adminScopedRequest(t, http.DefaultClient, "POST", f.ts.URL+"/api/admin/knowledge/kn_link_a1/links", publishKey, map[string]any{"target_id": "kn_link_a3", "reason": "publish key"})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("publish key POST link = %d: %s", resp.StatusCode, body)
	}
	resp, body = adminScopedRequest(t, http.DefaultClient, "GET", f.ts.URL+"/api/admin/knowledge/kn_link_a1/links", publishKey, nil)
	requireForbiddenE4031(t, "publish key GET links", resp, body)
	resp, body = adminScopedRequest(t, http.DefaultClient, "GET", f.ts.URL+"/api/admin/knowledge/kn_link_a1/links", readKey, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("read key GET links = %d: %s", resp.StatusCode, body)
	}
	resp, body = adminScopedRequest(t, http.DefaultClient, "POST", f.ts.URL+"/api/admin/knowledge/kn_link_a1/links", readKey, map[string]any{"target_id": "kn_link_a2", "reason": "read key"})
	requireForbiddenE4031(t, "read key POST link", resp, body)

	// DELETE removes both directions (publish scope) and is idempotent.
	resp, body = adminScopedRequest(t, http.DefaultClient, "DELETE", f.ts.URL+"/api/admin/knowledge/kn_link_a1/links/kn_link_a2", publishKey, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("DELETE manual link = %d: %s", resp.StatusCode, body)
	}
	var delOut struct {
		Deleted bool `json:"deleted"`
	}
	if err := json.Unmarshal(body, &delOut); err != nil || !delOut.Deleted {
		t.Fatalf("DELETE response = %s (%v)", body, err)
	}
	edges, _ = f.st.ListActivationEdges(context.Background())
	for _, e := range edges {
		if e.EdgeType == "explicit_link" && e.Source == "manual" &&
			((e.SrcID == "kn_link_a1" && e.DstID == "kn_link_a2") || (e.SrcID == "kn_link_a2" && e.DstID == "kn_link_a1")) {
			t.Fatalf("manual link survived DELETE: %+v", e)
		}
	}
	resp, body = adminScopedRequest(t, http.DefaultClient, "DELETE", f.ts.URL+"/api/admin/knowledge/kn_link_a1/links/kn_link_a2", publishKey, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("second DELETE = %d: %s", resp.StatusCode, body)
	}
	if err := json.Unmarshal(body, &delOut); err != nil || delOut.Deleted {
		t.Fatalf("second DELETE response = %s (%v), want deleted=false", body, err)
	}

	// Audits exist for manual add/remove.
	events, _ := f.st.ListAudit(context.Background(), 200, 0)
	added, removed := 0, 0
	for _, e := range events {
		if e.Action == "activation_manual_link_added" {
			added++
		}
		if e.Action == "activation_manual_link_removed" {
			removed++
		}
	}
	if added < 2 || removed != 1 {
		t.Fatalf("manual link audits: added=%d removed=%d", added, removed)
	}
}

func TestActivationGraphHealthAPIAndScopes(t *testing.T) {
	f := newACLIsolationFixture(t)
	f.seedKnowledge(t, "kn_health_1", f.aclA, "Health one", "health one content")
	f.seedKnowledge(t, "kn_health_2", f.aclA, "Health two", "health two content")
	f.seedKnowledge(t, "kn_health_3", f.aclA, "Health three", "health three content")

	resp, body := adminScopedRequest(t, http.DefaultClient, "GET", f.ts.URL+"/api/admin/activation/graph-health", f.adminKey, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET graph-health = %d: %s", resp.StatusCode, body)
	}
	var report service.ActivationGraphHealth
	if err := json.Unmarshal(body, &report); err != nil {
		t.Fatalf("decode graph health: %v (%s)", err, body)
	}
	if report.KnowledgeNodes != 3 || report.IsolatedKnowledgeCount != 3 || len(report.IsolatedKnowledge) != 3 {
		t.Fatalf("empty graph health = %+v", report)
	}
	if report.ABPrecheck.ActivationOnlyExposureRate != nil {
		t.Fatalf("exposure rate without search data = %v, want nil", *report.ABPrecheck.ActivationOnlyExposureRate)
	}
	if report.Ready || report.ABPrecheck.Ready {
		t.Fatalf("graph without exposure data must not be ready: %+v", report)
	}
	if report.ExplicitNeighborCapViolations != 0 {
		t.Fatalf("cap violations = %d, want 0", report.ExplicitNeighborCapViolations)
	}

	// Add a manual link and verify edge counts/degrees in the report.
	resp, body = adminScopedRequest(t, http.DefaultClient, "POST", f.ts.URL+"/api/admin/knowledge/kn_health_1/links", f.adminKey, map[string]any{"target_id": "kn_health_2", "reason": "health test"})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("POST link for health = %d: %s", resp.StatusCode, body)
	}
	resp, body = adminScopedRequest(t, http.DefaultClient, "GET", f.ts.URL+"/api/admin/activation/graph-health", f.adminKey, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET graph-health after link = %d: %s", resp.StatusCode, body)
	}
	if err := json.Unmarshal(body, &report); err != nil {
		t.Fatal(err)
	}
	if report.EdgeCounts.Total != 2 || report.EdgeCountsByType["explicit_link"] != 2 || report.EdgeCountsBySource["manual"] != 2 {
		t.Fatalf("edge counts after manual link = %+v", report.EdgeCounts)
	}
	if report.IsolatedKnowledgeCount != 1 || report.DegreeDistribution["1"] != 2 || report.DegreeDistribution["0"] != 1 {
		// kn_health_1 and _2 have degree 1; kn_health_3 is isolated (degree 0).
		t.Fatalf("degrees after manual link: isolated=%d dist=%v", report.IsolatedKnowledgeCount, report.DegreeDistribution)
	}
	if report.FeedbackEdgeCount != 0 || report.FeedbackEdgeShare != 0 {
		t.Fatalf("feedback edge counts = %d share %v", report.FeedbackEdgeCount, report.FeedbackEdgeShare)
	}
	if report.ExplicitNeighborCapViolations != 0 || report.ExplicitSourceCapViolations != 0 {
		t.Fatalf("cap violations after link = %d/%d", report.ExplicitNeighborCapViolations, report.ExplicitSourceCapViolations)
	}

	// POST is accepted as a read-only alias (health report is idempotent).
	resp, body = adminScopedRequest(t, http.DefaultClient, "POST", f.ts.URL+"/api/admin/activation/graph-health", f.adminKey, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST graph-health = %d: %s", resp.StatusCode, body)
	}

	// Scope: knowledge:read may GET; knowledge:publish may not; config:read may not.
	readKey := createScopedAdminKey(t, f, "snnv-health-read", []string{"knowledge:read"})
	resp, body = adminScopedRequest(t, http.DefaultClient, "GET", f.ts.URL+"/api/admin/activation/graph-health", readKey, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("knowledge:read GET graph-health = %d: %s", resp.StatusCode, body)
	}
	publishKey := createScopedAdminKey(t, f, "snnv-health-publish", []string{"knowledge:publish"})
	resp, body = adminScopedRequest(t, http.DefaultClient, "GET", f.ts.URL+"/api/admin/activation/graph-health", publishKey, nil)
	requireForbiddenE4031(t, "publish key GET graph-health", resp, body)
	configKey := createScopedAdminKey(t, f, "snnv-health-config", []string{"config:read"})
	resp, body = adminScopedRequest(t, http.DefaultClient, "GET", f.ts.URL+"/api/admin/activation/graph-health", configKey, nil)
	requireForbiddenE4031(t, "config key GET graph-health", resp, body)
	resp, body = adminScopedRequest(t, http.DefaultClient, "GET", f.ts.URL+"/api/admin/activation/graph-health", f.keyA, nil)
	requireForbiddenE4031(t, "rd-agent GET graph-health", resp, body)
}

func TestGraphHealthABPrecheckExposureRateAPI(t *testing.T) {
	f := newACLIsolationFixture(t)
	f.seedKnowledge(t, "kn_exp_1", f.aclA, "Exposure one", "exposure one content")
	f.seedKnowledge(t, "kn_exp_2", f.aclA, "Exposure two", "exposure two content")
	// Two eligible activation-enabled searches, one with activation-only items.
	// activation_only_exposure_rate = 1/2 = 0.5 => precheck ready.
	ctx := context.Background()
	now := domain.Now()
	if err := f.st.InsertSearchEvent(ctx, domain.SearchEvent{ID: "srch_exp_0", SessionID: "sess-exp", APIKeyID: f.keyAItem.ID, ActivationEnabled: true, ResultCount: 2, ActivationOnlyCount: 0, Results: `[{"knowledge_id":"kn_exp_1"},{"knowledge_id":"kn_exp_2"}]`, CreatedAt: now}); err != nil {
		t.Fatal(err)
	}
	if err := f.st.InsertSearchEvent(ctx, domain.SearchEvent{ID: "srch_exp_1", SessionID: "sess-exp", APIKeyID: f.keyAItem.ID, ActivationEnabled: true, ResultCount: 2, ActivationOnlyCount: 1, Results: `[{"knowledge_id":"kn_exp_1"},{"knowledge_id":"kn_exp_2","activation_only":true}]`, CreatedAt: now}); err != nil {
		t.Fatal(err)
	}
	// Add an edge so some knowledge is non-isolated and propagatable.
	if err := f.st.UpsertActivationEdge(ctx, domain.ActivationEdge{SrcID: "kn_exp_1", DstID: "kn_exp_2", EdgeType: "explicit_link", Weight: 0.8, Source: "manual", UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	if err := f.st.UpsertActivationEdge(ctx, domain.ActivationEdge{SrcID: "kn_exp_2", DstID: "kn_exp_1", EdgeType: "explicit_link", Weight: 0.8, Source: "manual", UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	resp, body := adminScopedRequest(t, http.DefaultClient, "GET", f.ts.URL+"/api/admin/activation/graph-health", f.adminKey, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET graph-health = %d: %s", resp.StatusCode, body)
	}
	var report service.ActivationGraphHealth
	if err := json.Unmarshal(body, &report); err != nil {
		t.Fatal(err)
	}
	if report.ABPrecheck.ActivationOnlyExposureRate == nil || math.Abs(*report.ABPrecheck.ActivationOnlyExposureRate-0.5) > 1e-9 {
		t.Fatalf("exposure rate = %v, want 0.5", report.ABPrecheck.ActivationOnlyExposureRate)
	}
	if report.ABPrecheck.ActivationOnlyExposedSearches != 1 || report.ABPrecheck.ActivationOnlyEligibleSearches != 2 {
		t.Fatalf("exposure counts = %d/%d, want 1/2", report.ABPrecheck.ActivationOnlyExposedSearches, report.ABPrecheck.ActivationOnlyEligibleSearches)
	}
	if !report.Ready || !report.ABPrecheck.Ready {
		t.Fatalf("precheck should be ready: precheck=%+v warnings=%v", report.ABPrecheck, report.Warnings)
	}
	// The summary itself exposes the exposure rate for monitor consumers.
	summary, err := f.srv.Svc.SearchFeedbackSummary(ctx, 30)
	if err != nil {
		t.Fatal(err)
	}
	if summary.ActivationOnlyExposureRate == nil || math.Abs(*summary.ActivationOnlyExposureRate-0.5) > 1e-9 {
		t.Fatalf("summary exposure rate = %v, want 0.5", summary.ActivationOnlyExposureRate)
	}
	if summary.ActivationOnlyExposedSearches != 1 || summary.ActivationOnlyEligibleSearches != 2 {
		t.Fatalf("summary exposure counts = %d/%d", summary.ActivationOnlyExposedSearches, summary.ActivationOnlyEligibleSearches)
	}
	// Auth: rd-agent key bound to ACL A is not an admin and cannot read health.
	resp, body = adminScopedRequest(t, http.DefaultClient, "GET", f.ts.URL+"/api/admin/activation/graph-health", f.keyA, nil)
	requireForbiddenE4031(t, "rd-agent graph-health", resp, body)
	// Unauthenticated is 401.
	resp, body = adminScopedRequest(t, http.DefaultClient, "GET", f.ts.URL+"/api/admin/activation/graph-health", "", nil)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated graph-health = %d: %s, want 401", resp.StatusCode, body)
	}
}

func TestActivationGraphHealthPostPrunesLegacyExplicitLinks(t *testing.T) {
	f := newACLIsolationFixture(t)
	ctx := context.Background()
	now := domain.Now()
	f.seedKnowledge(t, "legacy_hub", f.aclA, "Legacy hub", "legacy hub content")
	for i := 0; i < 21; i++ {
		id := fmt.Sprintf("legacy_n%02d", i)
		f.seedKnowledge(t, id, f.aclA, "Legacy neighbor", "legacy neighbor content")
		if err := f.st.UpsertActivationEdge(ctx, domain.ActivationEdge{
			SrcID: "legacy_hub", DstID: id, EdgeType: "explicit_link", Weight: 0.8, Source: "legacy", UpdatedAt: now,
		}); err != nil {
			t.Fatal(err)
		}
	}
	// GET is read-only: it reports the violation without pruning.
	resp, body := adminScopedRequest(t, http.DefaultClient, "GET", f.ts.URL+"/api/admin/activation/graph-health", f.adminKey, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET graph-health = %d: %s", resp.StatusCode, body)
	}
	var getReport service.ActivationGraphHealth
	if err := json.Unmarshal(body, &getReport); err != nil {
		t.Fatalf("decode GET graph-health: %v (%s)", err, body)
	}
	if getReport.ExplicitNeighborCapViolations != 1 || getReport.PrunedExplicitLinks != 0 {
		t.Fatalf("GET graph-health = violations %d pruned %d, want 1/0", getReport.ExplicitNeighborCapViolations, getReport.PrunedExplicitLinks)
	}
	var edgeCount int
	if err := f.st.DB.QueryRowContext(ctx, "SELECT COUNT(*) FROM activation_edge WHERE edge_type = 'explicit_link'").Scan(&edgeCount); err != nil {
		t.Fatal(err)
	}
	if edgeCount != 21 {
		t.Fatalf("GET graph-health mutated explicit edges: %d, want 21", edgeCount)
	}

	// POST runs the prune first and returns the summary count; the health
	// report reflects the repaired graph.
	resp, body = adminScopedRequest(t, http.DefaultClient, "POST", f.ts.URL+"/api/admin/activation/graph-health", f.adminKey, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST graph-health = %d: %s", resp.StatusCode, body)
	}
	var postReport service.ActivationGraphHealth
	if err := json.Unmarshal(body, &postReport); err != nil {
		t.Fatalf("decode POST graph-health: %v (%s)", err, body)
	}
	if postReport.PrunedExplicitLinks != 1 || postReport.ExplicitNeighborCapViolations != 0 || postReport.ExplicitSourceCapViolations != 0 {
		t.Fatalf("POST graph-health = pruned %d violations %d/%d, want 1/0/0", postReport.PrunedExplicitLinks, postReport.ExplicitNeighborCapViolations, postReport.ExplicitSourceCapViolations)
	}
	// Idempotent POST: nothing left to prune.
	resp, body = adminScopedRequest(t, http.DefaultClient, "POST", f.ts.URL+"/api/admin/activation/graph-health", f.adminKey, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("second POST graph-health = %d: %s", resp.StatusCode, body)
	}
	var again service.ActivationGraphHealth
	if err := json.Unmarshal(body, &again); err != nil {
		t.Fatal(err)
	}
	if again.PrunedExplicitLinks != 0 || again.ExplicitNeighborCapViolations != 0 {
		t.Fatalf("second POST graph-health = pruned %d violations %d, want 0/0", again.PrunedExplicitLinks, again.ExplicitNeighborCapViolations)
	}
}
