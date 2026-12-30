package api

import (
	"context"
	"encoding/json"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Jarcem/SEAN/internal/domain"
	"github.com/Jarcem/SEAN/internal/service"
	"github.com/Jarcem/SEAN/internal/snneval"
	"github.com/Jarcem/SEAN/internal/store"
)

func seedErrorCitationSearch(t *testing.T, st *store.Store, id string, enabled bool, createdAt string, rows []domain.SearchFeedback) {
	t.Helper()
	ctx := context.Background()
	refs := make([]domain.SearchResultRef, 0, len(rows))
	activationOnly := 0
	for _, r := range rows {
		refs = append(refs, domain.SearchResultRef{KnowledgeID: r.KnowledgeID, ActivationOnly: r.ActivationOnly})
		if r.ActivationOnly {
			activationOnly++
		}
	}
	raw, err := json.Marshal(refs)
	if err != nil {
		t.Fatal(err)
	}
	if createdAt == "" {
		createdAt = domain.Now()
	}
	if err := st.InsertSearchEvent(ctx, domain.SearchEvent{
		ID: id, APIKeyID: "key_agent", ActivationEnabled: enabled,
		ResultCount: len(refs), ActivationOnlyCount: activationOnly,
		Results: string(raw), CreatedAt: createdAt,
	}); err != nil {
		t.Fatal(err)
	}
	for i := range rows {
		rows[i].SearchID = id
		if rows[i].TaskOutcome == "" {
			rows[i].TaskOutcome = "success"
		}
		if rows[i].Actor == "" {
			rows[i].Actor = "key:agent"
		}
		if rows[i].CreatedAt == "" {
			rows[i].CreatedAt = createdAt
		}
		if rows[i].UpdatedAt == "" {
			rows[i].UpdatedAt = createdAt
		}
	}
	if err := st.ReplaceSearchFeedback(ctx, id, rows); err != nil {
		t.Fatal(err)
	}
}

func requireErrCode(t *testing.T, label string, resp *http.Response, body []byte, wantStatus int, wantCode string) {
	t.Helper()
	if resp.StatusCode != wantStatus {
		t.Fatalf("%s = %d, want %d: %s", label, resp.StatusCode, wantStatus, body)
	}
	if wantCode != "" && !strings.Contains(string(body), wantCode) {
		t.Fatalf("%s body = %s, want code %s", label, body, wantCode)
	}
}

func TestErrorCitationReviewAPIValidationDerivationAndScope(t *testing.T) {
	f := newACLIsolationFixture(t)
	seedErrorCitationSearch(t, f.st, "srch_api_on", true, domain.Now(), []domain.SearchFeedback{
		{KnowledgeID: "k_a", Verdict: "adopted", ActivationOnly: true},
		{KnowledgeID: "k_b", Verdict: "adopted", ActivationOnly: false},
		{KnowledgeID: "k_c", Verdict: "rejected"},
		{KnowledgeID: "k_d", Verdict: "unused"},
		{KnowledgeID: "k_e", Verdict: "adopted", Actor: "alice"},
	})
	seedErrorCitationSearch(t, f.st, "srch_api_off", false, domain.Now(), []domain.SearchFeedback{
		{KnowledgeID: "k_f", Verdict: "adopted", ActivationOnly: false},
	})

	postReview := func(token string, body any) (*http.Response, []byte) {
		t.Helper()
		return adminScopedRequest(t, http.DefaultClient, "POST", f.ts.URL+"/api/admin/error-citation/reviews", token, body)
	}
	getReviews := func(token, query string) (*http.Response, []byte) {
		t.Helper()
		return adminScopedRequest(t, http.DefaultClient, "GET", f.ts.URL+"/api/admin/error-citation/reviews"+query, token, nil)
	}

	// Valid submission: client-supplied arm/activation_only are ignored and the
	// server derives arm="on" and activation_only=true from the stored data.
	resp, body := postReview(f.adminKey, map[string]any{
		"search_id": "srch_api_on", "knowledge_id": "k_a", "reviewer": "reviewer-1",
		"verdict": "wrong", "note": "misstates the rollout date",
		"reviewed_at": "2026-12-20T12:00:00+08:00",
		"arm":         "off", "activation_only": false,
	})
	requireErrCode(t, "valid review", resp, body, http.StatusOK, "")
	var first service.ErrorCitationReviewResult
	if err := json.Unmarshal(body, &first); err != nil {
		t.Fatalf("decode review result: %v (%s)", err, body)
	}
	if !first.Created || first.Arm != "on" || !first.ActivationOnly {
		t.Fatalf("server-derived fields wrong (spoofed arm/activation_only must be ignored): %+v", first)
	}
	if !strings.HasPrefix(first.ID, "ecr_") || first.Verdict != "wrong" || first.Reviewer != "reviewer-1" {
		t.Fatalf("unexpected stored review: %+v", first.ErrorCitationReview)
	}
	if first.ReviewedAt != "2026-12-20T04:00:00Z" {
		t.Fatalf("reviewed_at = %q, want normalized UTC 2026-12-20T04:00:00Z", first.ReviewedAt)
	}
	if first.CreatedAt == "" || first.UpdatedAt == "" {
		t.Fatalf("timestamps missing: %+v", first.ErrorCitationReview)
	}

	// Upsert by (search_id, knowledge_id, reviewer): same row, created=false.
	resp, body = postReview(f.adminKey, map[string]any{
		"search_id": "srch_api_on", "knowledge_id": "k_a", "reviewer": "reviewer-1",
		"verdict": "correct", "note": "after re-reading", "reviewed_at": "2026-12-21T00:00:00Z",
	})
	requireErrCode(t, "update review", resp, body, http.StatusOK, "")
	var second service.ErrorCitationReviewResult
	if err := json.Unmarshal(body, &second); err != nil {
		t.Fatal(err)
	}
	if second.Created || second.ID != first.ID || second.CreatedAt != first.CreatedAt {
		t.Fatalf("upsert should update in place: first=%+v second=%+v", first.ErrorCitationReview, second.ErrorCitationReview)
	}
	if second.Verdict != "correct" || second.Note != "after re-reading" {
		t.Fatalf("update not persisted: %+v", second.ErrorCitationReview)
	}

	// A second reviewer on the same item creates another row.
	resp, body = postReview(f.adminKey, map[string]any{
		"search_id": "srch_api_on", "knowledge_id": "k_a", "reviewer": "reviewer-2",
		"verdict": "irrelevant", "reviewed_at": "2026-12-22T00:00:00Z",
	})
	requireErrCode(t, "second reviewer", resp, body, http.StatusOK, "")
	var third service.ErrorCitationReviewResult
	if err := json.Unmarshal(body, &third); err != nil {
		t.Fatal(err)
	}
	if !third.Created || third.ID == first.ID {
		t.Fatalf("second reviewer should create a distinct review: %+v", third)
	}

	// Off arm derives arm="off" and activation_only=false.
	resp, body = postReview(f.adminKey, map[string]any{
		"search_id": "srch_api_off", "knowledge_id": "k_f", "reviewer": "reviewer-1",
		"verdict": "outdated", "reviewed_at": "2026-12-23T00:00:00Z",
	})
	requireErrCode(t, "off-arm review", resp, body, http.StatusOK, "")
	var off service.ErrorCitationReviewResult
	if err := json.Unmarshal(body, &off); err != nil {
		t.Fatal(err)
	}
	if off.Arm != "off" || off.ActivationOnly {
		t.Fatalf("off-arm derivation = %+v, want arm=off activation_only=false", off.ErrorCitationReview)
	}

	// Validation failures.
	bad := []struct {
		name   string
		body   any
		status int
		code   string
	}{
		{"missing reviewer", map[string]any{"search_id": "srch_api_on", "knowledge_id": "k_b", "verdict": "correct"}, 400, "E4001"},
		{"self review", map[string]any{"search_id": "srch_api_on", "knowledge_id": "k_e", "reviewer": "alice", "verdict": "correct"}, 400, "E4001"},
		{"self review case-insensitive", map[string]any{"search_id": "srch_api_on", "knowledge_id": "k_e", "reviewer": " ALICE ", "verdict": "correct"}, 400, "E4001"},
		{"rejected feedback", map[string]any{"search_id": "srch_api_on", "knowledge_id": "k_c", "reviewer": "reviewer-1", "verdict": "wrong"}, 400, "E4001"},
		{"unused feedback", map[string]any{"search_id": "srch_api_on", "knowledge_id": "k_d", "reviewer": "reviewer-1", "verdict": "wrong"}, 400, "E4001"},
		{"knowledge not returned", map[string]any{"search_id": "srch_api_on", "knowledge_id": "k_zzz", "reviewer": "reviewer-1", "verdict": "wrong"}, 400, "E4001"},
		{"invalid verdict", map[string]any{"search_id": "srch_api_on", "knowledge_id": "k_b", "reviewer": "reviewer-1", "verdict": "maybe"}, 400, "E4001"},
		{"invalid reviewed_at", map[string]any{"search_id": "srch_api_on", "knowledge_id": "k_b", "reviewer": "reviewer-1", "verdict": "correct", "reviewed_at": "yesterday"}, 400, "E4001"},
		{"missing search", map[string]any{"search_id": "srch_missing", "knowledge_id": "k_b", "reviewer": "reviewer-1", "verdict": "correct"}, 404, "E4041"},
		{"malformed body", []any{}, 400, "E4001"},
	}
	for _, tc := range bad {
		t.Run(tc.name, func(t *testing.T) {
			resp, body := postReview(f.adminKey, tc.body)
			requireErrCode(t, tc.name, resp, body, tc.status, tc.code)
			if tc.name == "self review" && !strings.Contains(strings.ToLower(string(body)), "self-review") {
				t.Fatalf("self-review error should explain itself: %s", body)
			}
			if tc.name == "rejected feedback" && !strings.Contains(string(body), "adopted") {
				t.Fatalf("non-adopted error should mention adopted: %s", body)
			}
		})
	}

	// Authorization: POST requires knowledge/* + approve; GET requires knowledge/* + read.
	readKey := createScopedAdminKey(t, f, "ecr-read-admin", []string{"knowledge:read"})
	approveKey := createScopedAdminKey(t, f, "ecr-approve-admin", []string{"knowledge:approve"})
	var reviewList struct {
		Items []domain.ErrorCitationReview `json:"items"`
		Limit int                          `json:"limit"`
	}
	resp, body = getReviews(readKey, "")
	requireErrCode(t, "read-scope GET", resp, body, http.StatusOK, "")
	if err := json.Unmarshal(body, &reviewList); err != nil || len(reviewList.Items) != 3 {
		t.Fatalf("read-scope GET body = %s (err=%v), want 3 reviews", body, err)
	}
	resp, body = postReview(readKey, map[string]any{"search_id": "srch_api_on", "knowledge_id": "k_b", "reviewer": "reviewer-1", "verdict": "correct"})
	requireErrCode(t, "read-scope POST", resp, body, http.StatusForbidden, "E4031")

	resp, body = getReviews(approveKey, "")
	requireErrCode(t, "approve-scope GET", resp, body, http.StatusForbidden, "E4031")
	resp, body = postReview(approveKey, map[string]any{})
	requireErrCode(t, "approve-scope POST invalid body", resp, body, http.StatusBadRequest, "E4001")

	// Non-admin authenticated keys and unauthenticated callers are rejected.
	resp, body = getReviews(f.keyA, "")
	requireErrCode(t, "non-admin GET", resp, body, http.StatusForbidden, "E4031")
	resp, body = postReview(f.keyA, map[string]any{})
	requireErrCode(t, "non-admin POST", resp, body, http.StatusForbidden, "E4031")
	resp, body = getReviews("", "")
	requireErrCode(t, "unauthenticated GET", resp, body, http.StatusUnauthorized, "E4011")
}

func TestErrorCitationReviewListJSONLAndMonitor(t *testing.T) {
	srv, st, _, adminKey := testAPIServer(t)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	seedErrorCitationSearch(t, st, "srch_l1", true, domain.Now(), []domain.SearchFeedback{
		{KnowledgeID: "k_a", Verdict: "adopted", ActivationOnly: true},
		{KnowledgeID: "k_b", Verdict: "adopted"},
	})
	seedErrorCitationSearch(t, st, "srch_l2", false, domain.Now(), []domain.SearchFeedback{
		{KnowledgeID: "k_c", Verdict: "adopted"},
	})
	postReview := func(body map[string]any) {
		t.Helper()
		resp, raw := postJSON(t, http.DefaultClient, ts.URL+"/api/admin/error-citation/reviews", adminKey, body)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("POST review = %d: %s", resp.StatusCode, raw)
		}
	}
	postReview(map[string]any{"search_id": "srch_l1", "knowledge_id": "k_a", "reviewer": "alice", "verdict": "wrong", "note": "wrong quote", "reviewed_at": "2026-12-10T10:00:00Z"})
	postReview(map[string]any{"search_id": "srch_l1", "knowledge_id": "k_a", "reviewer": "bob", "verdict": "correct", "reviewed_at": "2026-12-11T10:00:00Z"})
	postReview(map[string]any{"search_id": "srch_l1", "knowledge_id": "k_b", "reviewer": "alice", "verdict": "correct", "reviewed_at": "2026-12-12T10:00:00Z"})
	postReview(map[string]any{"search_id": "srch_l2", "knowledge_id": "k_c", "reviewer": "alice", "verdict": "outdated", "reviewed_at": "2026-12-13T10:00:00Z"})

	doGet := func(path string) (*http.Response, []byte) {
		t.Helper()
		req, err := http.NewRequest("GET", ts.URL+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+adminKey)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		raw, _ := io.ReadAll(resp.Body)
		return resp, raw
	}
	var list struct {
		Items []domain.ErrorCitationReview `json:"items"`
		Limit int                          `json:"limit"`
	}
	resp, raw := doGet("/api/admin/error-citation/reviews")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET reviews = %d: %s", resp.StatusCode, raw)
	}
	if err := json.Unmarshal(raw, &list); err != nil {
		t.Fatalf("decode list: %v (%s)", err, raw)
	}
	if list.Limit != service.DefaultErrorCitationReviewLimit || len(list.Items) != 4 {
		t.Fatalf("list limit=%d items=%d, want default limit and 4 reviews", list.Limit, len(list.Items))
	}
	// Newest reviewed_at first.
	wantOrder := []struct{ search, knowledge, reviewer string }{
		{"srch_l2", "k_c", "alice"},
		{"srch_l1", "k_b", "alice"},
		{"srch_l1", "k_a", "bob"},
		{"srch_l1", "k_a", "alice"},
	}
	for i, want := range wantOrder {
		got := list.Items[i]
		if got.SearchID != want.search || got.KnowledgeID != want.knowledge || got.Reviewer != want.reviewer {
			t.Fatalf("item[%d] = %s/%s/%s, want %s/%s/%s", i, got.SearchID, got.KnowledgeID, got.Reviewer, want.search, want.knowledge, want.reviewer)
		}
	}
	for _, it := range list.Items {
		if it.SearchID == "srch_l1" && it.KnowledgeID == "k_a" {
			if it.Arm != "on" || !it.ActivationOnly {
				t.Fatalf("l1/k_a derived fields = %+v, want arm=on activation_only=true", it)
			}
		}
		if it.SearchID == "srch_l2" && it.KnowledgeID == "k_c" {
			if it.Arm != "off" || it.ActivationOnly {
				t.Fatalf("l2/k_c derived fields = %+v, want arm=off activation_only=false", it)
			}
		}
	}

	// Filters: search_id, limit, since.
	resp, raw = doGet("/api/admin/error-citation/reviews?search_id=srch_l1")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("filtered list = %d: %s", resp.StatusCode, raw)
	}
	if err := json.Unmarshal(raw, &list); err != nil || len(list.Items) != 3 {
		t.Fatalf("search_id filter items = %d (err=%v), want 3", len(list.Items), err)
	}
	for _, it := range list.Items {
		if it.SearchID != "srch_l1" {
			t.Fatalf("search_id filter leaked %+v", it)
		}
	}
	resp, raw = doGet("/api/admin/error-citation/reviews?limit=2")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("limit list = %d: %s", resp.StatusCode, raw)
	}
	if err := json.Unmarshal(raw, &list); err != nil || len(list.Items) != 2 || list.Items[0].SearchID != "srch_l2" || list.Items[1].KnowledgeID != "k_b" {
		t.Fatalf("limit=2 list = %+v (err=%v), want newest two", list.Items, err)
	}
	resp, raw = doGet("/api/admin/error-citation/reviews?since=2026-12-12T00:00:00Z")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("since list = %d: %s", resp.StatusCode, raw)
	}
	if err := json.Unmarshal(raw, &list); err != nil || len(list.Items) != 2 {
		t.Fatalf("since filter items = %d (err=%v), want 2", len(list.Items), err)
	}
	for _, it := range list.Items {
		if it.ReviewedAt < "2026-12-12T00:00:00Z" {
			t.Fatalf("since filter leaked %+v", it)
		}
	}
	// Invalid list params are 400s.
	for _, q := range []string{"?format=xml", "?since=yesterday"} {
		resp, raw = doGet("/api/admin/error-citation/reviews" + q)
		requireErrCode(t, "invalid list param "+q, resp, raw, http.StatusBadRequest, "E4001")
	}

	// JSONL export is consumable by the offline sean-eval review-report parser.
	resp, raw = doGet("/api/admin/error-citation/reviews?format=jsonl")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("jsonl export = %d: %s", resp.StatusCode, raw)
	}
	if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "application/x-ndjson") {
		t.Fatalf("jsonl Content-Type = %q, want application/x-ndjson", ct)
	}
	if disp := resp.Header.Get("Content-Disposition"); !strings.Contains(disp, "error-citation-reviews.jsonl") {
		t.Fatalf("jsonl Content-Disposition = %q", disp)
	}
	lines := 0
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		if strings.TrimSpace(line) != "" {
			lines++
		}
	}
	if lines != 4 {
		t.Fatalf("jsonl export has %d lines, want 4:\n%s", lines, raw)
	}
	// Export shape matches snneval.ReviewRecord exactly (8 fields max).
	firstLine := strings.SplitN(strings.TrimSpace(string(raw)), "\n", 2)[0]
	var fields map[string]any
	if err := json.Unmarshal([]byte(firstLine), &fields); err != nil {
		t.Fatalf("jsonl line invalid: %v (%s)", err, firstLine)
	}
	for _, k := range []string{"search_id", "knowledge_id", "arm", "activation_only", "reviewer", "verdict", "reviewed_at"} {
		if _, ok := fields[k]; !ok {
			t.Fatalf("jsonl line missing %q: %s", k, firstLine)
		}
	}
	for _, k := range []string{"id", "created_at", "updated_at", "note"} {
		if _, ok := fields[k]; ok {
			t.Fatalf("jsonl export should only carry review-report fields, found %q: %s", k, firstLine)
		}
	}
	records, err := snneval.ParseReviews(strings.NewReader(string(raw)))
	if err != nil {
		t.Fatalf("sean-eval ParseReviews rejected export: %v", err)
	}
	if len(records) != 4 {
		t.Fatalf("parsed %d records, want 4", len(records))
	}
	summary := snneval.EvaluateReviews(records, snneval.NewReviewProtocol("export.jsonl", "sha", len(records)))
	if summary.Totals.ReviewRows != 4 || summary.Totals.ReviewedItems != 3 || summary.Totals.Errors != 2 || summary.Totals.Disagreements != 1 {
		t.Fatalf("offline review-report totals = %+v, want rows=4 items=3 errors=2 disagreements=1", summary.Totals)
	}
	if summary.ByArm["on"].ReviewedRows != 3 || summary.ByArm["off"].ReviewedRows != 1 {
		t.Fatalf("offline arm rows = on:%d off:%d, want 3/1", summary.ByArm["on"].ReviewedRows, summary.ByArm["off"].ReviewedRows)
	}

	// Filtered searches that match nothing produce an empty JSONL body (still valid input).
	resp, raw = doGet("/api/admin/error-citation/reviews?search_id=srch_none&format=jsonl")
	if resp.StatusCode != http.StatusOK || strings.TrimSpace(string(raw)) != "" {
		t.Fatalf("empty jsonl export = %d %q, want 200 with empty body", resp.StatusCode, raw)
	}

	// Monitor: error_citation overall + by-arm counts/rates, alongside the
	// existing feedback.by_activation_enabled block.
	checkMonitor := func() map[string]any {
		t.Helper()
		req, _ := http.NewRequest("GET", ts.URL+"/api/admin/monitor", nil)
		req.Header.Set("Authorization", "Bearer "+adminKey)
		mresp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer mresp.Body.Close()
		mraw, _ := io.ReadAll(mresp.Body)
		if mresp.StatusCode != http.StatusOK {
			t.Fatalf("monitor = %d: %s", mresp.StatusCode, mraw)
		}
		var mon map[string]any
		if err := json.Unmarshal(mraw, &mon); err != nil {
			t.Fatal(err)
		}
		return mon
	}
	mon := checkMonitor()
	fb, ok := mon["feedback"].(map[string]any)
	if !ok {
		t.Fatalf("monitor missing feedback: %+v", mon)
	}
	if _, ok := fb["by_activation_enabled"].(map[string]any); !ok {
		t.Fatalf("monitor feedback.by_activation_enabled missing: %+v", fb)
	}
	ec, ok := fb["error_citation"].(map[string]any)
	if !ok {
		t.Fatalf("monitor feedback.error_citation missing: %+v", fb)
	}
	if ec["reviewed_adopted_items"] != float64(3) || ec["errors"] != float64(2) {
		t.Fatalf("monitor error_citation = %+v, want reviewed_adopted_items=3 errors=2", ec)
	}
	if rate, _ := ec["error_citation_rate"].(float64); math.Abs(rate-2.0/3.0) > 1e-9 {
		t.Fatalf("monitor error_citation_rate = %v, want 2/3", ec["error_citation_rate"])
	}
	arms, ok := ec["by_activation_enabled"].(map[string]any)
	if !ok {
		t.Fatalf("monitor error_citation.by_activation_enabled missing: %+v", ec)
	}
	onArm, ok := arms["on"].(map[string]any)
	if !ok {
		t.Fatalf("monitor error_citation on arm missing: %+v", arms)
	}
	offArm, ok := arms["off"].(map[string]any)
	if !ok {
		t.Fatalf("monitor error_citation off arm missing: %+v", arms)
	}
	if onArm["reviewed_adopted_items"] != float64(2) || onArm["errors"] != float64(1) {
		t.Fatalf("monitor on arm = %+v, want reviewed=2 errors=1", onArm)
	}
	if rate, _ := onArm["error_citation_rate"].(float64); math.Abs(rate-0.5) > 1e-9 {
		t.Fatalf("monitor on rate = %v, want 0.5", onArm["error_citation_rate"])
	}
	if offArm["reviewed_adopted_items"] != float64(1) || offArm["errors"] != float64(1) {
		t.Fatalf("monitor off arm = %+v, want reviewed=1 errors=1", offArm)
	}
	if rate, _ := offArm["error_citation_rate"].(float64); math.Abs(rate-1.0) > 1e-9 {
		t.Fatalf("monitor off rate = %v, want 1", offArm["error_citation_rate"])
	}
}

func TestMonitorErrorCitationEmptyDenominatorIsNullAndLegacyFeedback(t *testing.T) {
	srv, st, _, adminKey := testAPIServer(t)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	// Legacy feedback row created before error-citation reviews existed: it is
	// adopted but never reviewed, so the denominator stays 0 and rates are null.
	seedErrorCitationSearch(t, st, "srch_legacy", true, domain.Now(), []domain.SearchFeedback{
		{KnowledgeID: "k_legacy", Verdict: "adopted"},
	})

	req, _ := http.NewRequest("GET", ts.URL+"/api/admin/monitor", nil)
	req.Header.Set("Authorization", "Bearer "+adminKey)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("monitor = %d: %s", resp.StatusCode, raw)
	}
	if !strings.Contains(string(raw), `"error_citation_rate":null`) {
		t.Fatalf("monitor payload should encode empty-denominator rate as JSON null:\n%s", raw)
	}
	var mon struct {
		Feedback struct {
			ErrorCitation struct {
				ReviewedAdoptedItems int            `json:"reviewed_adopted_items"`
				Errors               int            `json:"errors"`
				ErrorCitationRate    *float64       `json:"error_citation_rate"`
				ByActivationEnabled  map[string]any `json:"by_activation_enabled"`
			} `json:"error_citation"`
		} `json:"feedback"`
	}
	if err := json.Unmarshal(raw, &mon); err != nil {
		t.Fatal(err)
	}
	ec := mon.Feedback.ErrorCitation
	if ec.ReviewedAdoptedItems != 0 || ec.Errors != 0 || ec.ErrorCitationRate != nil {
		t.Fatalf("empty error_citation = %+v, want 0/0/null", ec)
	}
	for _, arm := range []string{"on", "off"} {
		armObj, ok := ec.ByActivationEnabled[arm].(map[string]any)
		if !ok {
			t.Fatalf("error_citation missing arm %q: %+v", arm, ec.ByActivationEnabled)
		}
		if armObj["reviewed_adopted_items"] != float64(0) || armObj["errors"] != float64(0) || armObj["error_citation_rate"] != nil {
			t.Fatalf("empty %s arm = %+v, want 0/0/null", arm, armObj)
		}
	}
	// Existing feedback aggregates still work on legacy rows.
	var rawMon map[string]any
	if err := json.Unmarshal(raw, &rawMon); err != nil {
		t.Fatal(err)
	}
	fb := rawMon["feedback"].(map[string]any)
	if fb["adopted"] != float64(1) || fb["searches_with_feedback"] != float64(1) {
		t.Fatalf("legacy feedback aggregate = %+v, want adopted=1 searches_with_feedback=1", fb)
	}
}
