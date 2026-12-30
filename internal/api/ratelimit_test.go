package api

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestAllowedUploadExtension(t *testing.T) {
	ok := []string{"a.txt", "b.MD", "c.markdown", "d.csv", "e.json", "f.html", "g.htm", "h.docx", "i.xlsx", "j.pdf"}
	for _, n := range ok {
		if !allowedUploadExtension(n) {
			t.Fatalf("%s should be allowed", n)
		}
	}
	bad := []string{"a.exe", "b.zip", "c.png", "d.unknown", "e"}
	for _, n := range bad {
		if allowedUploadExtension(n) {
			t.Fatalf("%s should be rejected", n)
		}
	}
}

func TestRateLimitMiddleware(t *testing.T) {
	var calls int
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.WriteHeader(http.StatusNoContent)
	})
	h := (&Server{}).rateLimit(2, time.Minute, next)
	for i := 0; i < 2; i++ {
		req := httptest.NewRequest(http.MethodPost, "/x", nil)
		req.RemoteAddr = "10.0.0.1:1234"
		rec := httptest.NewRecorder()
		h(rec, req)
		if rec.Code != http.StatusNoContent {
			t.Fatalf("call %d status = %d, want 204", i, rec.Code)
		}
	}
	req := httptest.NewRequest(http.MethodPost, "/x", nil)
	req.RemoteAddr = "10.0.0.1:1234"
	rec := httptest.NewRecorder()
	h(rec, req)
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("third call status = %d, want 429", rec.Code)
	}
	if calls != 2 {
		t.Fatalf("handler calls = %d, want 2", calls)
	}
}

func requireRateLimitedE4291(t *testing.T, label string, resp *http.Response, body []byte) {
	t.Helper()
	if resp.StatusCode != http.StatusTooManyRequests || !strings.Contains(string(body), "E4291") {
		t.Fatalf("%s = %d: %s, want 429 E4291", label, resp.StatusCode, body)
	}
}

func TestAgentSearchRateLimitIndependentBudgetsAndNoSelftestTurnLimit(t *testing.T) {
	f := newACLIsolationFixture(t)
	query := "rate limit search record"
	f.seedKnowledge(t, "kn_rate_a", f.aclA, "Rate limit record", query+" rateonlytoken")

	searchURL := f.ts.URL + "/api/agent/search"
	// A normal under-limit request with a valid key still works.
	resp, body := agentPostJSON(t, searchURL, f.keyA, nil, map[string]any{"query": query})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("under-limit search = %d: %s, want 200", resp.StatusCode, body)
	}
	// The limiter wraps authentication (same order as login/import): the
	// remaining budget is consumed by fast unauthenticated requests (401) until
	// the next request is rejected with 429 before auth runs.
	for i := 1; i < AgentSearchRateLimitPerMinute; i++ {
		resp, body = agentPostJSON(t, searchURL, "invalid-key", nil, map[string]any{"query": query})
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("search request %d/limit = %d: %s, want 401 while under limit", i+1, resp.StatusCode, body)
		}
	}
	resp, body = agentPostJSON(t, searchURL, f.keyA, nil, map[string]any{"query": query})
	requireRateLimitedE4291(t, "search over limit", resp, body)

	// The search budget is independent from recall and wiki-hint budgets.
	resp, body = agentPostJSON(t, f.ts.URL+"/api/agent/recall", f.keyA, nil, map[string]any{"user_message": query})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("recall after search limit = %d: %s, want 200 (independent budget)", resp.StatusCode, body)
	}
	resp, body = agentPostJSON(t, f.ts.URL+"/api/agent/wiki-hint", f.keyA, nil, map[string]any{
		"query": query, "session_id": "rl-sess", "turn_id": "rl-turn",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("wiki-hint after search limit = %d: %s, want 200 (independent budget)", resp.StatusCode, body)
	}

	// Selftest and turn are deliberately not rate-limited: even past the agent
	// search budget they keep returning 401 (auth), never 429.
	for _, path := range []string{"/api/agent/selftest", "/api/agent/turn"} {
		for i := 0; i < AgentSearchRateLimitPerMinute+10; i++ {
			resp, body = agentPostJSON(t, f.ts.URL+path, "", nil, map[string]any{"query": "x", "session_id": "rl-s", "turn_id": "rl-t"})
			if resp.StatusCode != http.StatusUnauthorized {
				t.Fatalf("%s request %d = %d: %s, want 401 (never rate-limited)", path, i+1, resp.StatusCode, body)
			}
		}
	}
}

func TestAgentRecallRateLimit(t *testing.T) {
	f := newACLIsolationFixture(t)
	query := "rate limit recall record"
	f.seedKnowledge(t, "kn_rate_recall", f.aclA, "Recall rate limit record", query+" recallonlytoken")

	recallURL := f.ts.URL + "/api/agent/recall"
	resp, body := agentPostJSON(t, recallURL, f.keyA, nil, map[string]any{"user_message": query})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("under-limit recall = %d: %s, want 200", resp.StatusCode, body)
	}
	for i := 1; i < AgentRecallRateLimitPerMinute; i++ {
		resp, body = agentPostJSON(t, recallURL, "invalid-key", nil, map[string]any{"user_message": query})
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("recall request %d/limit = %d: %s, want 401 while under limit", i+1, resp.StatusCode, body)
		}
	}
	resp, body = agentPostJSON(t, recallURL, f.keyA, nil, map[string]any{"user_message": query})
	requireRateLimitedE4291(t, "recall over limit", resp, body)

	// Search has its own budget.
	resp, body = agentPostJSON(t, f.ts.URL+"/api/agent/search", f.keyA, nil, map[string]any{"query": query})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("search after recall limit = %d: %s, want 200 (independent budget)", resp.StatusCode, body)
	}
}

func TestAgentWikiHintRateLimit(t *testing.T) {
	f := newACLIsolationFixture(t)
	query := "rate limit wiki hint record"
	f.seedKnowledge(t, "kn_rate_hint", f.aclA, "Hint rate limit record", query+" hintonelytoken")

	hintURL := f.ts.URL + "/api/agent/wiki-hint"
	resp, body := agentPostJSON(t, hintURL, f.keyA, nil, map[string]any{
		"query": query, "session_id": "rl2-sess", "turn_id": "rl2-turn",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("under-limit wiki-hint = %d: %s, want 200", resp.StatusCode, body)
	}
	for i := 1; i < AgentWikiHintRateLimitPerMinute; i++ {
		resp, body = agentPostJSON(t, hintURL, "invalid-key", nil, map[string]any{"query": query})
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("wiki-hint request %d/limit = %d: %s, want 401 while under limit", i+1, resp.StatusCode, body)
		}
	}
	resp, body = agentPostJSON(t, hintURL, f.keyA, nil, map[string]any{
		"query": query, "session_id": "rl2-sess", "turn_id": "rl2-turn-2",
	})
	requireRateLimitedE4291(t, "wiki-hint over limit", resp, body)

	// Search and recall budgets are separate from wiki-hint.
	resp, body = agentPostJSON(t, f.ts.URL+"/api/agent/search", f.keyA, nil, map[string]any{"query": query})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("search after wiki-hint limit = %d: %s, want 200 (independent budget)", resp.StatusCode, body)
	}
	resp, body = agentPostJSON(t, f.ts.URL+"/api/agent/recall", f.keyA, nil, map[string]any{"user_message": query})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("recall after wiki-hint limit = %d: %s, want 200 (independent budget)", resp.StatusCode, body)
	}
}
