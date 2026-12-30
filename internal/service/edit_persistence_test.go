package service

import (
	"context"
	"sync"
	"testing"

	"github.com/Jarcem/SEAN/internal/backend"
	"github.com/Jarcem/SEAN/internal/domain"
	"github.com/Jarcem/SEAN/internal/store"
)

// recordingSearchBackend is a fake SearchBackend that records every Index call
// so tests can assert exactly what ReconcileIndex (or an edit flow) pushed.
type recordingSearchBackend struct {
	mu      sync.Mutex
	indexed []backend.IndexChunk
}

func (r *recordingSearchBackend) Index(ctx context.Context, chunks []backend.IndexChunk) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.indexed = append(r.indexed, chunks...)
	return nil
}

func (r *recordingSearchBackend) Search(ctx context.Context, query backend.SearchQuery) ([]backend.SearchHit, error) {
	return nil, nil
}

func (r *recordingSearchBackend) DeleteKnowledge(ctx context.Context, knowledgeIDs []string) error {
	return nil
}

func (r *recordingSearchBackend) Health(ctx context.Context) error { return nil }

func (r *recordingSearchBackend) reset() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.indexed = nil
}

func (r *recordingSearchBackend) chunks() []backend.IndexChunk {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]backend.IndexChunk, len(r.indexed))
	copy(out, r.indexed)
	return out
}

type editFixture struct {
	id           string
	title        string
	summary      string
	project      string
	domainName   string
	acl          string
	status       string
	owner        string
	confidence   float64
	validTo      *string
	withEvidence bool
	chunkPage    int
	chunkSource  string
}

const editCompanionChunk = "companion chunk text"

func testEmbedF32(s *Service, text string) []float32 {
	vec64 := s.Embedder.Embed(text)
	vec := make([]float32, len(vec64))
	for i := range vec64 {
		vec[i] = float32(vec64[i])
	}
	return vec
}

func seedEditableKnowledge(t *testing.T, s *Service, f editFixture) domain.Knowledge {
	t.Helper()
	ctx := context.Background()
	now := "2026-01-01T00:00:00Z"
	k := domain.Knowledge{
		ID:              f.id,
		NodeID:          "node_" + f.id,
		Title:           f.title,
		Summary:         f.summary,
		ProjectID:       f.project,
		KnowledgeDomain: f.domainName,
		ACLPolicyID:     f.acl,
		Status:          f.status,
		Confidence:      f.confidence,
		SourceType:      "manual",
		ValidTo:         f.validTo,
		Version:         1,
		CreatedAt:       now,
		UpdatedAt:       now,
		Owner:           f.owner,
	}
	chunks := []domain.KnowledgeChunk{
		{ID: f.id + "_chunk0", KnowledgeID: f.id, ChunkIndex: 0, Content: f.summary, ContentHash: sha256Hex([]byte(f.summary)), Embedding: testEmbedF32(s, f.summary), ACLPolicyID: f.acl, PageNo: f.chunkPage, SourceDocID: f.chunkSource},
		{ID: f.id + "_chunk1", KnowledgeID: f.id, ChunkIndex: 1, Content: editCompanionChunk, ContentHash: sha256Hex([]byte(editCompanionChunk)), Embedding: testEmbedF32(s, editCompanionChunk), ACLPolicyID: f.acl, PageNo: 9, SourceDocID: "doc-companion"},
	}
	var evidence []domain.Evidence
	if f.withEvidence {
		evidence = []domain.Evidence{{
			ID: f.id + "_ev", KnowledgeID: f.id, ChunkID: f.id + "_chunk0", EvidenceType: "doc",
			RefPath: "doc://" + f.id, PageNo: f.chunkPage, Quote: f.summary,
			SourceDocumentID: f.chunkSource, ContentHash: evidenceHashForQuote(f.summary),
			Verification: VerificationVerifiedChunk, VerifiedAt: now,
		}}
	}
	if err := s.St.SaveKnowledgeBundle(ctx, k, chunks, evidence, "seed"); err != nil {
		t.Fatalf("seed knowledge: %v", err)
	}
	return k
}

// editPersistenceFlows lists the four manual-edit entry points that rewrite
// chunk 0. updatesTitle is false for ApplyWikiDraft, which only updates summary.
var editPersistenceFlows = []struct {
	name         string
	flow         string
	updatesTitle bool
}{
	{"EditKnowledge", "edit_knowledge", true},
	{"CorrectKnowledge", "correct_knowledge", true},
	{"EditWikiContent", "edit_wiki_content", true},
	{"ApplyWikiDraft", "apply_wiki_draft", false},
}

func runEditFlow(t *testing.T, s *Service, k domain.Knowledge, flow, newTitle, newSummary string) error {
	t.Helper()
	ctx := context.Background()
	switch flow {
	case "edit_knowledge":
		_, err := s.EditKnowledge(ctx, k.ID, EditKnowledgeInput{Title: newTitle, Summary: newSummary}, "admin")
		return err
	case "correct_knowledge":
		_, err := s.CorrectKnowledge(ctx, k.ID, newTitle, newSummary, "admin")
		return err
	case "edit_wiki_content":
		_, _, err := s.EditWikiContent(ctx, k.NodeID, newTitle, newSummary, "admin")
		return err
	case "apply_wiki_draft":
		now := domain.Now()
		d := domain.WikiDraft{ID: domain.NewID("wd"), KnowledgeID: k.ID, NodeID: k.NodeID, Content: "# " + newTitle + "\n\n" + newSummary + "\n", Status: "draft", CreatedAt: now, UpdatedAt: now}
		if err := s.St.InsertWikiDraft(ctx, d); err != nil {
			return err
		}
		_, err := s.ApplyWikiDraft(ctx, d.ID, "admin")
		return err
	default:
		t.Fatalf("unknown edit flow %q", flow)
		return nil
	}
}

func assertEditedChunk(t *testing.T, s *Service, st *store.Store, knowledgeID, newSummary string, wantACL string, wantPage int, wantSource string) {
	t.Helper()
	chunks, err := st.GetKnowledgeChunks(context.Background(), knowledgeID)
	if err != nil {
		t.Fatal(err)
	}
	if len(chunks) != 2 {
		t.Fatalf("chunk count = %d, want 2: %+v", len(chunks), chunks)
	}
	c := chunks[0]
	if c.ID != knowledgeID+"_chunk0" || c.KnowledgeID != knowledgeID || c.ChunkIndex != 0 {
		t.Fatalf("first chunk identity changed: %+v", c)
	}
	if c.Content != newSummary {
		t.Fatalf("SQL chunk content = %q, want edited summary %q", c.Content, newSummary)
	}
	if wantHash := sha256Hex([]byte(newSummary)); c.ContentHash != wantHash {
		t.Fatalf("SQL chunk content_hash = %q, want %q", c.ContentHash, wantHash)
	}
	wantEmb := testEmbedF32(s, newSummary)
	if len(c.Embedding) != len(wantEmb) {
		t.Fatalf("SQL chunk embedding len = %d, want %d", len(c.Embedding), len(wantEmb))
	}
	for i := range wantEmb {
		if c.Embedding[i] != wantEmb[i] {
			t.Fatalf("SQL chunk embedding[%d] = %v, want %v", i, c.Embedding[i], wantEmb[i])
		}
	}
	if c.ACLPolicyID != wantACL || c.PageNo != wantPage || c.SourceDocID != wantSource {
		t.Fatalf("SQL chunk chained metadata = acl %q page %d source %q, want acl %q page %d source %q", c.ACLPolicyID, c.PageNo, c.SourceDocID, wantACL, wantPage, wantSource)
	}
	// The non-edited sibling chunk must stay intact.
	other := chunks[1]
	if other.ID != knowledgeID+"_chunk1" || other.Content != editCompanionChunk || other.ContentHash != sha256Hex([]byte(editCompanionChunk)) || other.ACLPolicyID != wantACL || other.PageNo != 9 || other.SourceDocID != "doc-companion" {
		t.Fatalf("sibling chunk changed: %+v", other)
	}
}

func TestEditKnowledgePersistsFieldsAndClearsValidTo(t *testing.T) {
	ctx := context.Background()
	s, st, acl := testService(t)
	fake := &recordingSearchBackend{}
	s.Search = fake
	vt := "2030-01-01T00:00:00Z"
	k := seedEditableKnowledge(t, s, editFixture{
		id: "k_fields", title: "Seed title", summary: "seed summary text",
		project: "proj-old", domainName: "domain-old", acl: acl, status: "active",
		owner: "alice", confidence: 0.9, withEvidence: true, validTo: &vt,
		chunkPage: 3, chunkSource: "doc-source",
	})

	edited, err := s.EditKnowledge(ctx, k.ID, EditKnowledgeInput{
		Title:           "Edited title",
		Summary:         "Edited summary text",
		ProjectID:       "proj-new",
		KnowledgeDomain: "domain-new",
		ClearValidTo:    true,
	}, "admin")
	if err != nil {
		t.Fatal(err)
	}
	got, err := st.GetKnowledge(ctx, k.ID)
	if err != nil {
		t.Fatal(err)
	}
	if edited.ProjectID != "proj-new" || edited.KnowledgeDomain != "domain-new" || edited.ValidTo != nil {
		t.Fatalf("returned knowledge did not reflect field changes: %+v", edited)
	}
	if got.Title != "Edited title" || got.Summary != "Edited summary text" {
		t.Fatalf("title/summary not persisted: %+v", got)
	}
	if got.ProjectID != "proj-new" || got.KnowledgeDomain != "domain-new" {
		t.Fatalf("project_id/knowledge_domain not persisted: project=%q domain=%q", got.ProjectID, got.KnowledgeDomain)
	}
	if got.ValidTo != nil {
		t.Fatalf("valid_to was not cleared: %q", *got.ValidTo)
	}
	if got.Confidence != 0.9 || got.Status != "active" || got.Version != 2 || got.UpdatedAt == k.UpdatedAt {
		t.Fatalf("confidence/status/version/updated_at not persisted: %+v", got)
	}
	if got.CreatedAt != k.CreatedAt || got.Owner != "alice" || got.ACLPolicyID != acl {
		t.Fatalf("untouched fields changed: %+v", got)
	}
	assertEditedChunk(t, s, st, k.ID, "Edited summary text", acl, 3, "doc-source")
	assertKnowledgeVersionCount(t, st, k.ID, 2)
	indexed := fake.chunks()
	if len(indexed) != 1 || indexed[0].ID != k.ID+"_chunk0" || indexed[0].Text != "Edited summary text" {
		t.Fatalf("active edit did not index edited chunk: %+v", indexed)
	}

	// A second edit that sets valid_to and omits project/domain must keep the
	// previously persisted project/domain and store the new validity deadline.
	fake.reset()
	edited2, err := s.EditKnowledge(ctx, k.ID, EditKnowledgeInput{
		Title:   "Edited title again",
		Summary: "Edited summary after valid_to set",
		ValidTo: "2031-05-06T07:08:09Z",
	}, "admin")
	if err != nil {
		t.Fatal(err)
	}
	got2, err := st.GetKnowledge(ctx, k.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got2.ProjectID != "proj-new" || got2.KnowledgeDomain != "domain-new" {
		t.Fatalf("second edit lost project/domain: project=%q domain=%q", got2.ProjectID, got2.KnowledgeDomain)
	}
	if got2.ValidTo == nil || *got2.ValidTo != "2031-05-06T07:08:09Z" {
		t.Fatalf("valid_to not persisted: got %v, want 2031-05-06T07:08:09Z", got2.ValidTo)
	}
	if edited2.Version != 3 || got2.Version != 3 || got2.UpdatedAt == got.UpdatedAt {
		t.Fatalf("second edit did not bump version/updated_at: %+v", got2)
	}
	assertEditedChunk(t, s, st, k.ID, "Edited summary after valid_to set", acl, 3, "doc-source")
	assertKnowledgeVersionCount(t, st, k.ID, 3)
	if indexed := fake.chunks(); len(indexed) != 1 || indexed[0].Text != "Edited summary after valid_to set" {
		t.Fatalf("second active edit did not index edited chunk: %+v", indexed)
	}
}

func assertKnowledgeVersionCount(t *testing.T, st *store.Store, knowledgeID string, want int) {
	t.Helper()
	var n int
	if err := st.DB.QueryRowContext(context.Background(), "SELECT COUNT(*) FROM knowledge_version WHERE knowledge_id=?", knowledgeID).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != want {
		t.Fatalf("knowledge_version rows = %d, want %d", n, want)
	}
}

func TestEditFlowsPersistFirstChunkInSQL(t *testing.T) {
	for _, status := range []string{"active", "provisional"} {
		for _, tc := range editPersistenceFlows {
			t.Run(tc.name+"/"+status, func(t *testing.T) {
				ctx := context.Background()
				s, st, acl := testService(t)
				fake := &recordingSearchBackend{}
				s.Search = fake
				f := editFixture{
					id: "k_flow", title: "Seed title", summary: "old summary text",
					project: "proj", domainName: "delivery", acl: acl, status: status,
					chunkPage: 3, chunkSource: "doc-source",
				}
				if status == "active" {
					f.owner = "alice"
					f.confidence = 0.9
					f.withEvidence = true
				} else {
					f.confidence = 0.4
				}
				k := seedEditableKnowledge(t, s, f)
				newTitle := "Edited " + tc.name + " title"
				newSummary := "edited summary for " + tc.name + " " + status
				if err := runEditFlow(t, s, k, tc.flow, newTitle, newSummary); err != nil {
					t.Fatalf("%s: %v", tc.flow, err)
				}
				got, err := st.GetKnowledge(ctx, k.ID)
				if err != nil {
					t.Fatal(err)
				}
				wantTitle := newTitle
				if !tc.updatesTitle {
					wantTitle = k.Title
				}
				if got.Title != wantTitle {
					t.Fatalf("title = %q, want %q", got.Title, wantTitle)
				}
				if got.Summary != newSummary {
					t.Fatalf("summary = %q, want %q", got.Summary, newSummary)
				}
				if got.Version != k.Version+1 {
					t.Fatalf("version = %d, want %d", got.Version, k.Version+1)
				}
				if got.Status != status {
					t.Fatalf("status = %q, want %q", got.Status, status)
				}
				if got.ProjectID != f.project || got.KnowledgeDomain != f.domainName || got.Confidence != f.confidence || got.Owner != f.owner {
					t.Fatalf("unrelated knowledge fields changed: %+v", got)
				}
				assertEditedChunk(t, s, st, k.ID, newSummary, acl, 3, "doc-source")
				indexed := fake.chunks()
				if status == "active" {
					if len(indexed) != 1 || indexed[0].ID != k.ID+"_chunk0" || indexed[0].Text != newSummary {
						t.Fatalf("active %s did not index the edited chunk: %+v", tc.name, indexed)
					}
				} else if len(indexed) != 0 {
					t.Fatalf("provisional %s must not index chunks, got %+v", tc.name, indexed)
				}
			})
		}
	}
}

func TestReconcileIndexUsesEditedChunkContent(t *testing.T) {
	for _, tc := range editPersistenceFlows {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			s, st, acl := testService(t)
			fake := &recordingSearchBackend{}
			s.Search = fake
			k := seedEditableKnowledge(t, s, editFixture{
				id: "k_reconcile", title: "Seed title", summary: "old summary text that must not be reindexed",
				project: "proj", domainName: "delivery", acl: acl, status: "active",
				owner: "alice", confidence: 0.9, withEvidence: true, chunkPage: 4, chunkSource: "doc-rec",
			})
			newTitle := "Reconciled " + tc.name + " title"
			newSummary := "edited summary for reconcile " + tc.name
			if err := runEditFlow(t, s, k, tc.flow, newTitle, newSummary); err != nil {
				t.Fatalf("%s: %v", tc.flow, err)
			}
			// The authoritative SQL chunk must already hold the edited text.
			assertEditedChunk(t, s, st, k.ID, newSummary, acl, 4, "doc-rec")

			// Incremental reconcile only writes dirty/drifted state rows; the
			// edit flow above already indexed the edited chunk and cleared
			// dirty through the CAS. Simulate a missed event-path mark (as if
			// the process crashed after the chunk commit) so reconcile has to
			// re-read the edited chunks from SQL.
			if err := st.InvalidateKnowledgeIndex(ctx, k.ID); err != nil {
				t.Fatalf("invalidate index state: %v", err)
			}

			// Re-index from SQL with the fake backend: it must push the edited
			// content, never the stale pre-edit SQL content.
			fake.reset()
			indexed, err := s.ReconcileIndex(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if indexed != 1 {
				t.Fatalf("ReconcileIndex indexed %d knowledge items, want 1", indexed)
			}
			chunks := fake.chunks()
			if len(chunks) != 2 {
				t.Fatalf("ReconcileIndex pushed %d chunks, want 2: %+v", len(chunks), chunks)
			}
			var edited *backend.IndexChunk
			for i := range chunks {
				if chunks[i].Text == "old summary text that must not be reindexed" {
					t.Fatalf("ReconcileIndex re-indexed stale SQL content: %+v", chunks[i])
				}
				if chunks[i].ID == k.ID+"_chunk0" {
					edited = &chunks[i]
				}
			}
			if edited == nil {
				t.Fatalf("ReconcileIndex did not push edited chunk: %+v", chunks)
			}
			if edited.KnowledgeID != k.ID || edited.Text != newSummary {
				t.Fatalf("re-indexed chunk = %+v, want text %q", *edited, newSummary)
			}
			wantEmb := testEmbedF32(s, newSummary)
			if len(edited.Embedding) != len(wantEmb) {
				t.Fatalf("re-indexed embedding len = %d, want %d", len(edited.Embedding), len(wantEmb))
			}
			for i := range wantEmb {
				if edited.Embedding[i] != float64(wantEmb[i]) {
					t.Fatalf("re-indexed embedding[%d] = %v, want %v", i, edited.Embedding[i], wantEmb[i])
				}
			}
		})
	}
}

func TestReconcileIndexSkipsProvisionalEditedKnowledge(t *testing.T) {
	ctx := context.Background()
	s, st, acl := testService(t)
	fake := &recordingSearchBackend{}
	s.Search = fake
	k := seedEditableKnowledge(t, s, editFixture{
		id: "k_prov_reconcile", title: "Seed title", summary: "old provisional summary",
		project: "proj", domainName: "delivery", acl: acl, status: "provisional",
		confidence: 0.4, chunkPage: 5, chunkSource: "doc-prov",
	})
	newSummary := "edited provisional summary"
	if _, err := s.EditKnowledge(ctx, k.ID, EditKnowledgeInput{Title: "Edited provisional title", Summary: newSummary}, "admin"); err != nil {
		t.Fatal(err)
	}
	got, err := st.GetKnowledge(ctx, k.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "provisional" {
		t.Fatalf("status = %q, want provisional", got.Status)
	}
	// The chunk must be persisted even while provisional, but not indexed.
	assertEditedChunk(t, s, st, k.ID, newSummary, acl, 5, "doc-prov")
	if indexed := fake.chunks(); len(indexed) != 0 {
		t.Fatalf("provisional edit must not index chunks: %+v", indexed)
	}
	n, err := s.ReconcileIndex(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("ReconcileIndex indexed %d items, want 0 for provisional-only store", n)
	}
	if indexed := fake.chunks(); len(indexed) != 0 {
		t.Fatalf("ReconcileIndex indexed provisional knowledge: %+v", indexed)
	}
	assertEditedChunk(t, s, st, k.ID, newSummary, acl, 5, "doc-prov")
}
