package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Jarcem/SEAN/internal/auth"
	"github.com/Jarcem/SEAN/internal/domain"
	"github.com/Jarcem/SEAN/internal/service"
)

// mcpToolCall invokes one MCP tool for token and reports whether the tool
// returned an error plus the textual payload/detail.
func mcpToolCall(t *testing.T, endpoint, token, name string, args map[string]any) (bool, string) {
	t.Helper()
	hc := &http.Client{Transport: bearerRoundTripper{base: http.DefaultTransport, token: token}}
	client := mcp.NewClient(&mcp.Implementation{Name: "feedback-permission-test", Version: "1.0"}, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	sess, err := client.Connect(ctx, &mcp.StreamableClientTransport{Endpoint: endpoint, HTTPClient: hc, DisableStandaloneSSE: true}, nil)
	if err != nil {
		t.Fatalf("mcp connect: %v", err)
	}
	defer sess.Close()
	res, err := sess.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		return true, err.Error()
	}
	var b strings.Builder
	for _, c := range res.Content {
		if tc, ok := c.(*mcp.TextContent); ok {
			b.WriteString(tc.Text)
		}
	}
	return res.IsError, b.String()
}

func insertOwnedSearchEvent(t *testing.T, f *aclIsolationFixture, id, apiKeyID, knowledgeID string) {
	t.Helper()
	results, err := json.Marshal([]domain.SearchResultRef{{KnowledgeID: knowledgeID}})
	if err != nil {
		t.Fatal(err)
	}
	ev := domain.SearchEvent{
		ID: id, APIKeyID: apiKeyID, EntrySource: "test", ResultCount: 1,
		Results: string(results), CreatedAt: domain.Now(),
	}
	if err := f.st.InsertSearchEvent(context.Background(), ev); err != nil {
		t.Fatalf("insert search event %s: %v", id, err)
	}
}

// TestSearchFeedbackPermissionAction covers the independent feedback action
// end to end:
//   - an rd-agent key scoped only to legacy "search" can search and submit
//     feedback over HTTP and MCP;
//   - a key scoped only to "feedback" can submit feedback (HTTP + MCP) but
//     cannot search (HTTP or MCP);
//   - "knowledge:feedback" behaves like "feedback";
//   - maintenance-bot (no feedback in the role matrix) and read-only keys are
//     denied with 403 E4031;
//   - the audit action remains "search_feedback".
func TestSearchFeedbackPermissionAction(t *testing.T) {
	f := newACLIsolationFixture(t)
	const query = "feedback permission action record"
	f.seedKnowledge(t, "kn_fb_a", f.aclA, "Feedback permission record", query+" fbonlytoken")

	// ---- legacy "search" scope: search + feedback, HTTP and MCP ----
	legacyKey, _ := createScopedAPIKey(t, f, "legacy-search-feedback", auth.RoleRDAgent, f.aclA, []string{"search"})
	resp, body := agentPostJSON(t, f.ts.URL+"/api/agent/search", legacyKey, nil, map[string]any{"query": query})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("legacy search-scope HTTP search = %d: %s, want 200", resp.StatusCode, body)
	}
	searchOut := agentDecodeSearch(t, body)
	if searchOut.SearchID == "" {
		t.Fatalf("legacy search-scope response missing search_id: %s", body)
	}
	resp, body = agentPostJSON(t, f.ts.URL+"/api/search/feedback", legacyKey, nil, map[string]any{
		"search_id": searchOut.SearchID, "task_outcome": "success",
		"items": []map[string]any{{"knowledge_id": "kn_fb_a", "verdict": "adopted"}},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("legacy search-scope HTTP feedback = %d: %s, want 200", resp.StatusCode, body)
	}
	var fb service.SearchFeedbackResult
	if err := json.Unmarshal(body, &fb); err != nil || fb.SearchID != searchOut.SearchID || fb.Adopted != 1 {
		t.Fatalf("legacy feedback result = %s (%v), want adopted=1 for %s", body, err, searchOut.SearchID)
	}

	// Audit action for feedback stays search_feedback (not search).
	events, err := f.st.ListAudit(context.Background(), 500, 0)
	if err != nil {
		t.Fatalf("list audit: %v", err)
	}
	sawFeedbackAudit := false
	for _, ev := range events {
		if ev.Action == "search_feedback" && ev.ResourceID == searchOut.SearchID && ev.Decision == "allow" {
			sawFeedbackAudit = true
			break
		}
	}
	if !sawFeedbackAudit {
		t.Fatalf("audit trail missing search_feedback action for search %s", searchOut.SearchID)
	}

	// MCP search + MCP search_feedback work with the same legacy key.
	mcpOut := agentMCPSearchResponse(t, f.ts, legacyKey, map[string]any{"query": query})
	if mcpOut.SearchID == "" {
		t.Fatalf("legacy MCP search missing search_id: %+v", mcpOut)
	}
	isErr, text := mcpToolCall(t, f.ts.URL+"/mcp", legacyKey, "search_feedback", map[string]any{
		"search_id": mcpOut.SearchID, "task_outcome": "success",
		"items": []map[string]any{{"knowledge_id": "kn_fb_a", "verdict": "rejected"}},
	})
	if isErr {
		t.Fatalf("legacy MCP search_feedback denied: %s", text)
	}
	if !strings.Contains(text, mcpOut.SearchID) {
		t.Fatalf("legacy MCP search_feedback result = %s, want search_id %s", text, mcpOut.SearchID)
	}

	// Selftest reports feedback permission for a legacy search-scoped key.
	resp, body = agentPostJSON(t, f.ts.URL+"/api/agent/selftest", legacyKey, nil, map[string]any{})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("legacy selftest = %d: %s, want 200", resp.StatusCode, body)
	}
	var legacyReport agentSelftestResponse
	if err := json.Unmarshal(body, &legacyReport); err != nil {
		t.Fatalf("decode legacy selftest: %v (%s)", err, body)
	}
	if !agentStep(t, legacyReport, "feedback_permission").OK || !agentStep(t, legacyReport, "search_permission").OK {
		t.Fatalf("legacy selftest steps = %+v, want search=true feedback=true", legacyReport.Steps)
	}

	// ---- "feedback"-only scope: feedback allowed, search denied ----
	feedbackKey, feedbackItem := createScopedAPIKey(t, f, "feedback-only-scope", auth.RoleRDAgent, f.aclA, []string{"feedback"})
	resp, body = agentPostJSON(t, f.ts.URL+"/api/agent/search", feedbackKey, nil, map[string]any{"query": query})
	requireForbiddenE4031(t, "feedback-only HTTP search", resp, body)
	if _, denied, detail := mcpSearchProbe(t, f.ts, feedbackKey, query); !denied || !strings.Contains(detail, "E4031") {
		t.Fatalf("feedback-only MCP search = denied:%v detail:%q, want E4031", denied, detail)
	}
	// Search event owned by the feedback-only key (created by a prior search).
	const sidFeedbackOnly = "srch_fb_only_scope"
	insertOwnedSearchEvent(t, f, sidFeedbackOnly, feedbackItem.ID, "kn_fb_a")
	resp, body = agentPostJSON(t, f.ts.URL+"/api/search/feedback", feedbackKey, nil, map[string]any{
		"search_id": sidFeedbackOnly, "task_outcome": "success",
		"items": []map[string]any{{"knowledge_id": "kn_fb_a", "verdict": "adopted"}},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("feedback-only HTTP feedback = %d: %s, want 200", resp.StatusCode, body)
	}
	isErr, text = mcpToolCall(t, f.ts.URL+"/mcp", feedbackKey, "search_feedback", map[string]any{
		"search_id": sidFeedbackOnly, "task_outcome": "partial",
		"items": []map[string]any{{"knowledge_id": "kn_fb_a", "verdict": "rejected"}},
	})
	if isErr {
		t.Fatalf("feedback-only MCP search_feedback denied: %s", text)
	}
	resp, body = agentPostJSON(t, f.ts.URL+"/api/agent/selftest", feedbackKey, nil, map[string]any{})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("feedback-only selftest = %d: %s, want 200", resp.StatusCode, body)
	}
	var feedbackReport agentSelftestResponse
	if err := json.Unmarshal(body, &feedbackReport); err != nil {
		t.Fatalf("decode feedback-only selftest: %v (%s)", err, body)
	}
	if agentStep(t, feedbackReport, "search_permission").OK || !agentStep(t, feedbackReport, "feedback_permission").OK {
		t.Fatalf("feedback-only selftest steps = %+v, want search=false feedback=true", feedbackReport.Steps)
	}

	// ---- "knowledge:feedback" resource:action scope ----
	kfKey, kfItem := createScopedAPIKey(t, f, "knowledge-feedback-scope", auth.RoleRDAgent, f.aclA, []string{"knowledge:feedback"})
	const sidKnowledgeFeedback = "srch_knowledge_feedback_scope"
	insertOwnedSearchEvent(t, f, sidKnowledgeFeedback, kfItem.ID, "kn_fb_a")
	resp, body = agentPostJSON(t, f.ts.URL+"/api/search/feedback", kfKey, nil, map[string]any{
		"search_id": sidKnowledgeFeedback, "task_outcome": "success",
		"items": []map[string]any{{"knowledge_id": "kn_fb_a", "verdict": "adopted"}},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("knowledge:feedback HTTP feedback = %d: %s, want 200", resp.StatusCode, body)
	}
	resp, body = agentPostJSON(t, f.ts.URL+"/api/agent/search", kfKey, nil, map[string]any{"query": query})
	requireForbiddenE4031(t, "knowledge:feedback HTTP search", resp, body)

	// ---- maintenance-bot role is not granted feedback ----
	maintKey, _ := createScopedAPIKey(t, f, "maint-feedback-denied", auth.RoleMaintenanceBot, f.aclA, []string{"*"})
	resp, body = agentPostJSON(t, f.ts.URL+"/api/agent/search", maintKey, nil, map[string]any{"query": query})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("maintenance-bot HTTP search = %d: %s, want 200", resp.StatusCode, body)
	}
	maintOut := agentDecodeSearch(t, body)
	resp, body = agentPostJSON(t, f.ts.URL+"/api/search/feedback", maintKey, nil, map[string]any{
		"search_id": maintOut.SearchID, "task_outcome": "success",
		"items": []map[string]any{{"knowledge_id": "kn_fb_a", "verdict": "adopted"}},
	})
	requireForbiddenE4031(t, "maintenance-bot HTTP feedback", resp, body)
	isErr, text = mcpToolCall(t, f.ts.URL+"/mcp", maintKey, "search_feedback", map[string]any{
		"search_id": maintOut.SearchID, "task_outcome": "success",
		"items": []map[string]any{{"knowledge_id": "kn_fb_a", "verdict": "adopted"}},
	})
	if !isErr || !strings.Contains(text, "E4031") {
		t.Fatalf("maintenance-bot MCP search_feedback = isError:%v text:%q, want E4031", isErr, text)
	}

	// ---- read-only scope is denied feedback ----
	readOnlyKey, _ := createScopedAPIKey(t, f, "readonly-feedback-denied", auth.RoleRDAgent, f.aclA, []string{"read"})
	resp, body = agentPostJSON(t, f.ts.URL+"/api/search/feedback", readOnlyKey, nil, map[string]any{
		"search_id": searchOut.SearchID, "task_outcome": "success",
		"items": []map[string]any{{"knowledge_id": "kn_fb_a", "verdict": "adopted"}},
	})
	requireForbiddenE4031(t, "read-only HTTP feedback", resp, body)
	isErr, text = mcpToolCall(t, f.ts.URL+"/mcp", readOnlyKey, "search_feedback", map[string]any{
		"search_id": searchOut.SearchID, "task_outcome": "success",
		"items": []map[string]any{{"knowledge_id": "kn_fb_a", "verdict": "adopted"}},
	})
	if !isErr || !strings.Contains(text, "E4031") {
		t.Fatalf("read-only MCP search_feedback = isError:%v text:%q, want E4031", isErr, text)
	}
}
