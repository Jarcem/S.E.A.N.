package api

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/Jarcem/SEAN/internal/domain"
	"github.com/Jarcem/SEAN/internal/service"
)

func apiSha256Hex(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}

func apiEmbedF32(s *service.Service, text string) []float32 {
	vec := s.Embedder.Embed(text)
	out := make([]float32, len(vec))
	for i := range vec {
		out[i] = float32(vec[i])
	}
	return out
}

// seedVersionAPIKnowledge inserts active two-chunk knowledge with embeddings
// and verified evidence so PATCH edits keep it active and publish the wiki.
func seedVersionAPIKnowledge(t *testing.T, f *aclIsolationFixture, id, title, summary, companion string) domain.Knowledge {
	t.Helper()
	ctx := context.Background()
	now := domain.Now()
	k := domain.Knowledge{
		ID: id, NodeID: id, Title: title, Summary: summary,
		ProjectID: "proj-api", KnowledgeDomain: "delivery", ACLPolicyID: f.aclA,
		Status: "active", Confidence: 0.9, SourceType: "manual", Version: 1,
		Owner: "owner", CreatedAt: now, UpdatedAt: now,
	}
	chunks := []domain.KnowledgeChunk{
		{ID: id + "_chunk0", KnowledgeID: id, ChunkIndex: 0, Content: summary, ContentHash: apiSha256Hex(summary), Embedding: apiEmbedF32(f.srv.Svc, summary), ACLPolicyID: f.aclA, PageNo: 1, SourceDocID: "doc-" + id},
		{ID: id + "_chunk1", KnowledgeID: id, ChunkIndex: 1, Content: companion, ContentHash: apiSha256Hex(companion), Embedding: apiEmbedF32(f.srv.Svc, companion), ACLPolicyID: f.aclA, PageNo: 2, SourceDocID: "doc-" + id},
	}
	evidence := []domain.Evidence{{
		ID: id + "_ev", KnowledgeID: id, ChunkID: id + "_chunk0", EvidenceType: "doc",
		RefPath: "doc://" + id, PageNo: 1, Quote: summary, SourceDocumentID: "doc-" + id,
		ContentHash: apiSha256Hex(summary), Verification: service.VerificationVerifiedChunk, VerifiedAt: now,
	}}
	if err := f.st.SaveKnowledgeBundle(ctx, k, chunks, evidence, "api-seed"); err != nil {
		t.Fatalf("seed API version knowledge %s: %v", id, err)
	}
	return k
}

func apiPatchKnowledge(t *testing.T, f *aclIsolationFixture, token, id, title, summary string) domain.Knowledge {
	t.Helper()
	resp, body := adminScopedRequest(t, http.DefaultClient, "PATCH", f.ts.URL+"/api/admin/knowledge/"+id, token, map[string]any{"title": title, "summary": summary})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("PATCH knowledge %s = %d: %s", id, resp.StatusCode, body)
	}
	var out struct {
		Knowledge domain.Knowledge `json:"knowledge"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		t.Fatalf("decode PATCH knowledge: %v (%s)", err, body)
	}
	return out.Knowledge
}

func apiVersionRollbackAudits(t *testing.T, f *aclIsolationFixture, knowledgeID string) []domain.AuditEvent {
	t.Helper()
	events, err := f.st.ListAudit(context.Background(), 500, 0)
	if err != nil {
		t.Fatal(err)
	}
	out := []domain.AuditEvent{}
	for _, e := range events {
		if e.Action == "knowledge_version_rollback" && e.ResourceID == knowledgeID {
			out = append(out, e)
		}
	}
	return out
}

func TestKnowledgeVersionRollbackAPI(t *testing.T) {
	ctx := context.Background()
	f := newACLIsolationFixture(t)
	k := seedVersionAPIKnowledge(t, f, "k_api_rollback", "API original", "api original summary", "api companion chunk")

	// Two real PATCH edits: versions 2 and 3 with chunk snapshots and wiki pages.
	if got := apiPatchKnowledge(t, f, f.adminKey, k.ID, "API second", "api second summary"); got.Version != 2 || got.Status != "active" {
		t.Fatalf("after PATCH 1 = %+v", got)
	}
	if got := apiPatchKnowledge(t, f, f.adminKey, k.ID, "API third", "api third summary"); got.Version != 3 || got.Status != "active" {
		t.Fatalf("after PATCH 2 = %+v", got)
	}
	wikiBefore, tipBefore, err := f.srv.Svc.Wiki.Read(k.NodeID)
	if err != nil || !strings.Contains(wikiBefore, "api third summary") || tipBefore == "" {
		t.Fatalf("wiki before rollback: tip=%s content=%q err=%v", tipBefore, wikiBefore, err)
	}

	// Version history endpoint.
	resp, body := adminScopedRequest(t, http.DefaultClient, "GET", f.ts.URL+"/api/admin/knowledge/"+k.ID+"/versions", f.adminKey, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET versions = %d: %s", resp.StatusCode, body)
	}
	var versions struct {
		KnowledgeID    string                    `json:"knowledge_id"`
		CurrentVersion int                       `json:"current_version"`
		Status         string                    `json:"status"`
		Items          []domain.KnowledgeVersion `json:"items"`
	}
	if err := json.Unmarshal(body, &versions); err != nil {
		t.Fatalf("decode versions: %v (%s)", err, body)
	}
	if versions.KnowledgeID != k.ID || versions.CurrentVersion != 3 || versions.Status != "active" || len(versions.Items) != 3 {
		t.Fatalf("versions response = %+v", versions)
	}
	for i, want := range []struct {
		version int
		title   string
		summary string
	}{{1, "API original", "api original summary"}, {2, "API second", "api second summary"}, {3, "API third", "api third summary"}} {
		it := versions.Items[i]
		if it.Version != want.version || it.Title != want.title || it.Summary != want.summary {
			t.Fatalf("version item %d = %+v, want %+v", i, it, want)
		}
	}
	// Read-scoped admin key can list versions; publish-scoped key cannot (it
	// lacks knowledge/* + read); rd-agent cannot use admin routes.
	readKey := createScopedAdminKey(t, f, "r04-read", []string{"knowledge:read"})
	resp, body = adminScopedRequest(t, http.DefaultClient, "GET", f.ts.URL+"/api/admin/knowledge/"+k.ID+"/versions", readKey, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET versions with knowledge:read = %d: %s", resp.StatusCode, body)
	}
	publishKey := createScopedAdminKey(t, f, "r04-publish", []string{"knowledge:publish"})
	resp, body = adminScopedRequest(t, http.DefaultClient, "GET", f.ts.URL+"/api/admin/knowledge/"+k.ID+"/versions", publishKey, nil)
	if resp.StatusCode != http.StatusForbidden || !strings.Contains(string(body), "E4031") {
		t.Fatalf("GET versions with knowledge:publish = %d: %s, want 403 E4031", resp.StatusCode, body)
	}
	resp, body = adminScopedRequest(t, http.DefaultClient, "GET", f.ts.URL+"/api/admin/knowledge/"+k.ID+"/versions", f.keyA, nil)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("GET versions as rd-agent = %d: %s, want 403", resp.StatusCode, body)
	}
	resp, body = adminScopedRequest(t, http.DefaultClient, "GET", f.ts.URL+"/api/admin/knowledge/k_missing/versions", f.adminKey, nil)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("GET versions missing knowledge = %d: %s, want 404", resp.StatusCode, body)
	}

	// Rollback authorization: read-only key and rd-agent are denied; a
	// publish-scoped admin key is allowed.
	resp, body = adminScopedRequest(t, http.DefaultClient, "POST", f.ts.URL+"/api/admin/knowledge/"+k.ID+"/rollback", readKey, map[string]any{"version": 1})
	if resp.StatusCode != http.StatusForbidden || !strings.Contains(string(body), "E4031") {
		t.Fatalf("rollback with knowledge:read = %d: %s, want 403 E4031", resp.StatusCode, body)
	}
	resp, body = adminScopedRequest(t, http.DefaultClient, "POST", f.ts.URL+"/api/admin/knowledge/"+k.ID+"/rollback", f.keyA, map[string]any{"version": 1})
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("rollback as rd-agent = %d: %s, want 403", resp.StatusCode, body)
	}
	resp, body = adminScopedRequest(t, http.DefaultClient, "POST", f.ts.URL+"/api/admin/knowledge/"+k.ID+"/rollback", publishKey, map[string]any{"version": 1})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("rollback with knowledge:publish = %d: %s", resp.StatusCode, body)
	}
	var rolled struct {
		Knowledge domain.Knowledge `json:"knowledge"`
		Rolled    bool             `json:"rolled_back"`
	}
	if err := json.Unmarshal(body, &rolled); err != nil {
		t.Fatalf("decode rollback: %v (%s)", err, body)
	}
	got := rolled.Knowledge
	if !rolled.Rolled || got.Version != 1 || got.Title != "API original" || got.Summary != "api original summary" || got.Status != "active" {
		t.Fatalf("rollback response = %+v", rolled)
	}
	if got.ProjectID != "proj-api" || got.KnowledgeDomain != "delivery" || got.Confidence != 0.9 {
		t.Fatalf("rollback changed non-versioned fields: %+v", got)
	}

	// DB: restored metadata, chunks from the v1 snapshot with original ids,
	// evidence link intact, version chain and snapshots trimmed.
	stored, err := f.st.GetKnowledge(ctx, k.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.Version != 1 || stored.Title != "API original" || stored.Summary != "api original summary" || stored.Status != "active" {
		t.Fatalf("stored knowledge after rollback = %+v", stored)
	}
	chunks, err := f.st.GetKnowledgeChunks(ctx, k.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(chunks) != 2 {
		t.Fatalf("restored chunks = %d, want 2: %+v", len(chunks), chunks)
	}
	if chunks[0].ID != k.ID+"_chunk0" || chunks[0].Content != "api original summary" || chunks[0].ContentHash != apiSha256Hex("api original summary") {
		t.Fatalf("restored chunk0 = %+v", chunks[0])
	}
	if chunks[1].ID != k.ID+"_chunk1" || chunks[1].Content != "api companion chunk" {
		t.Fatalf("restored chunk1 = %+v", chunks[1])
	}
	ev, err := f.st.GetEvidenceForKnowledge(ctx, k.ID)
	if err != nil || len(ev) != 1 || ev[0].ChunkID != k.ID+"_chunk0" {
		t.Fatalf("evidence after rollback = %+v err=%v", ev, err)
	}
	if _, err := f.st.GetKnowledgeChunk(ctx, ev[0].ChunkID); err != nil {
		t.Fatalf("evidence chunk link broken after rollback: %v", err)
	}
	list, err := f.st.ListKnowledgeVersions(ctx, k.ID)
	if err != nil || len(list) != 1 || list[0].Version != 1 {
		t.Fatalf("versions after rollback = %+v err=%v", list, err)
	}
	for _, v := range []int{1, 2, 3} {
		// v1 keeps its two snapshot rows; trimmed v2/v3 snapshots are gone.
		want := 0
		if v == 1 {
			want = 2
		}
		if n, err := f.st.CountKnowledgeVersionChunks(ctx, k.ID, v); err != nil || n != want {
			t.Fatalf("snapshot rows version %d = %d err=%v, want %d", v, n, err, want)
		}
	}

	// Wiki republished from the restored content.
	wikiAfter, tipAfter, err := f.srv.Svc.Wiki.Read(k.NodeID)
	if err != nil {
		t.Fatalf("read wiki after rollback: %v", err)
	}
	if tipAfter == tipBefore || !strings.Contains(wikiAfter, "# API original") || !strings.Contains(wikiAfter, "api original summary") {
		t.Fatalf("wiki after rollback: tip=%s content=%q", tipAfter, wikiAfter)
	}

	// Audit records from/to versions and the acting key.
	audits := apiVersionRollbackAudits(t, f, k.ID)
	if len(audits) != 1 {
		t.Fatalf("rollback audit events = %d, want 1: %+v", len(audits), audits)
	}
	a := audits[0]
	if a.Decision != "allow" || a.ResourceType != "knowledge" || a.ACLPolicyID != f.aclA {
		t.Fatalf("rollback audit = %+v", a)
	}
	for _, want := range []string{"from_version=3", "to_version=1", "restored_status=active", "snapshot=true"} {
		if !strings.Contains(a.Detail, want) {
			t.Fatalf("rollback audit detail = %q, want %q", a.Detail, want)
		}
	}
}

func TestKnowledgeVersionRollbackAPIErrors(t *testing.T) {
	f := newACLIsolationFixture(t)
	k := seedVersionAPIKnowledge(t, f, "k_api_rb_err", "Errors original", "errors original summary", "errors companion")
	apiPatchKnowledge(t, f, f.adminKey, k.ID, "Errors second", "errors second summary")
	apiPatchKnowledge(t, f, f.adminKey, k.ID, "Errors third", "errors third summary")
	url := f.ts.URL + "/api/admin/knowledge/" + k.ID + "/rollback"

	// Missing knowledge -> 404.
	resp, body := adminScopedRequest(t, http.DefaultClient, "POST", f.ts.URL+"/api/admin/knowledge/k_missing/rollback", f.adminKey, map[string]any{"version": 1})
	if resp.StatusCode != http.StatusNotFound || !strings.Contains(string(body), "E4041") {
		t.Fatalf("rollback missing knowledge = %d: %s, want 404 E4041", resp.StatusCode, body)
	}
	// Missing version field / non-positive target -> 400.
	for _, payload := range []map[string]any{{}, {"version": 0}, {"version": -1}} {
		resp, body = adminScopedRequest(t, http.DefaultClient, "POST", url, f.adminKey, payload)
		if resp.StatusCode != http.StatusBadRequest || !strings.Contains(string(body), "E4001") {
			t.Fatalf("rollback payload %v = %d: %s, want 400 E4001", payload, resp.StatusCode, body)
		}
	}
	// Equal to current version -> 400.
	resp, body = adminScopedRequest(t, http.DefaultClient, "POST", url, f.adminKey, map[string]any{"version": 3})
	if resp.StatusCode != http.StatusBadRequest || !strings.Contains(string(body), "E4001") {
		t.Fatalf("rollback current version = %d: %s, want 400 E4001", resp.StatusCode, body)
	}
	// Newer than current -> 400.
	resp, body = adminScopedRequest(t, http.DefaultClient, "POST", url, f.adminKey, map[string]any{"version": 9})
	if resp.StatusCode != http.StatusBadRequest || !strings.Contains(string(body), "E4001") {
		t.Fatalf("rollback newer version = %d: %s, want 400 E4001", resp.StatusCode, body)
	}

	// Missing recorded target version row -> 404.
	if _, err := f.st.DB.ExecContext(context.Background(), "DELETE FROM knowledge_version WHERE knowledge_id = ? AND version = 2", k.ID); err != nil {
		t.Fatal(err)
	}
	resp, body = adminScopedRequest(t, http.DefaultClient, "POST", url, f.adminKey, map[string]any{"version": 2})
	if resp.StatusCode != http.StatusNotFound || !strings.Contains(string(body), "E4041") {
		t.Fatalf("rollback missing version = %d: %s, want 404 E4041", resp.StatusCode, body)
	}

	// None of the rejected calls changed the item, its versions or the audit.
	stored, err := f.st.GetKnowledge(context.Background(), k.ID)
	if err != nil || stored.Version != 3 || stored.Summary != "errors third summary" {
		t.Fatalf("rejected rollbacks changed knowledge: %+v err=%v", stored, err)
	}
	if audits := apiVersionRollbackAudits(t, f, k.ID); len(audits) != 0 {
		t.Fatalf("rejected rollbacks wrote audit events: %+v", audits)
	}
}

func TestKnowledgeVersionRollbackAPIAuditActorAndLegacy(t *testing.T) {
	ctx := context.Background()
	f := newACLIsolationFixture(t)
	k := seedVersionAPIKnowledge(t, f, "k_api_rb_legacy", "Legacy API original", "legacy api original summary", "legacy api companion")
	apiPatchKnowledge(t, f, f.adminKey, k.ID, "Legacy API second", "legacy api second summary")
	// Simulate a pre-R-04 version row without chunk snapshots.
	if _, err := f.st.DB.ExecContext(ctx, "DELETE FROM knowledge_version_chunk WHERE knowledge_id = ? AND version = 1", k.ID); err != nil {
		t.Fatal(err)
	}
	publishKey := createScopedAdminKey(t, f, "r04-legacy-publish", []string{"knowledge:publish"})
	resp, body := adminScopedRequest(t, http.DefaultClient, "POST", f.ts.URL+"/api/admin/knowledge/"+k.ID+"/rollback", publishKey, map[string]any{"version": 1})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("legacy rollback = %d: %s", resp.StatusCode, body)
	}
	var rolled struct {
		Knowledge domain.Knowledge `json:"knowledge"`
	}
	if err := json.Unmarshal(body, &rolled); err != nil {
		t.Fatalf("decode legacy rollback: %v (%s)", err, body)
	}
	if rolled.Knowledge.Version != 1 || rolled.Knowledge.Summary != "legacy api original summary" || rolled.Knowledge.Status != "active" {
		t.Fatalf("legacy rollback response = %+v", rolled.Knowledge)
	}
	chunks, err := f.st.GetKnowledgeChunks(ctx, k.ID)
	if err != nil || len(chunks) != 2 {
		t.Fatalf("legacy restored chunks = %+v err=%v", chunks, err)
	}
	if chunks[0].ID != k.ID+"_chunk0" || chunks[0].Content != "legacy api original summary" || chunks[1].Content != "legacy api companion" {
		t.Fatalf("legacy restored chunk content = %+v", chunks)
	}
	audits := apiVersionRollbackAudits(t, f, k.ID)
	if len(audits) != 1 || !strings.Contains(audits[0].Detail, "snapshot=false") {
		t.Fatalf("legacy rollback audit = %+v", audits)
	}
	if audits[0].Actor == "" || !strings.HasPrefix(audits[0].Actor, "key:") {
		t.Fatalf("legacy rollback audit actor = %q, want key subject", audits[0].Actor)
	}
	// The legacy version did not gain a fabricated snapshot.
	if n, _ := f.st.CountKnowledgeVersionChunks(ctx, k.ID, 1); n != 0 {
		t.Fatalf("legacy rollback fabricated v1 snapshot rows: %d", n)
	}
}
