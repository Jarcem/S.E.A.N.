package service

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/Jarcem/S.E.A.N/internal/domain"
	"github.com/Jarcem/S.E.A.N/internal/store"
	"github.com/Jarcem/S.E.A.N/internal/wiki"
)

// atomicEditState is the authoritative SQL state that a failed edit must leave
// exactly as it was: knowledge row, all chunks and the version chain.
type atomicEditState struct {
	knowledge domain.Knowledge
	chunks    []domain.KnowledgeChunk
	versions  int
}

func snapshotAtomicEditState(t *testing.T, st *store.Store, knowledgeID string) atomicEditState {
	t.Helper()
	ctx := context.Background()
	k, err := st.GetKnowledge(ctx, knowledgeID)
	if err != nil {
		t.Fatalf("snapshot knowledge: %v", err)
	}
	chunks, err := st.GetKnowledgeChunks(ctx, knowledgeID)
	if err != nil {
		t.Fatalf("snapshot chunks: %v", err)
	}
	var versions int
	if err := st.DB.QueryRowContext(ctx, "SELECT COUNT(*) FROM knowledge_version WHERE knowledge_id=?", knowledgeID).Scan(&versions); err != nil {
		t.Fatalf("snapshot knowledge_version count: %v", err)
	}
	return atomicEditState{knowledge: k, chunks: chunks, versions: versions}
}

func assertAtomicEditStateUnchanged(t *testing.T, st *store.Store, knowledgeID string, want atomicEditState) {
	t.Helper()
	got := snapshotAtomicEditState(t, st, knowledgeID)
	if !reflect.DeepEqual(got.knowledge, want.knowledge) {
		t.Fatalf("knowledge changed after rejected edit:\n got=%+v\nwant=%+v", got.knowledge, want.knowledge)
	}
	if !reflect.DeepEqual(got.chunks, want.chunks) {
		t.Fatalf("chunks changed after rejected edit:\n got=%+v\nwant=%+v", got.chunks, want.chunks)
	}
	if got.versions != want.versions {
		t.Fatalf("knowledge_version rows = %d, want %d", got.versions, want.versions)
	}
}

func installChunkUpdateFailureTrigger(t *testing.T, st *store.Store, chunkID string) {
	t.Helper()
	stmt := "CREATE TRIGGER fail_chunk_update BEFORE UPDATE ON knowledge_chunk WHEN OLD.id = '" + chunkID + "' BEGIN SELECT RAISE(ABORT, 'forced chunk update failure'); END"
	if _, err := st.DB.ExecContext(context.Background(), stmt); err != nil {
		t.Fatalf("install chunk update failure trigger: %v", err)
	}
}

func assertNoWikiCommit(t *testing.T, s *Service, nodeID string) {
	t.Helper()
	if s.Wiki == nil {
		return
	}
	if _, err := s.Wiki.Log(nodeID); !errors.Is(err, wiki.ErrNotFound) {
		t.Fatalf("expected no wiki commit for node %q, got err=%v", nodeID, err)
	}
}

func assertWikiDrafts(t *testing.T, s *Service, wantCount int, wantStatus string) {
	t.Helper()
	drafts, err := s.St.ListWikiDrafts(context.Background(), "", 100)
	if err != nil {
		t.Fatalf("list wiki drafts: %v", err)
	}
	if len(drafts) != wantCount {
		t.Fatalf("wiki draft count = %d, want %d: %+v", len(drafts), wantCount, drafts)
	}
	for _, d := range drafts {
		if d.Status != wantStatus {
			t.Fatalf("wiki draft %s status = %q, want %q", d.ID, d.Status, wantStatus)
		}
	}
}

func assertNoDecisionTickets(t *testing.T, s *Service) {
	t.Helper()
	tickets, err := s.St.ListDecisionTickets(context.Background(), "", 100)
	if err != nil {
		t.Fatalf("list decision tickets: %v", err)
	}
	if len(tickets) != 0 {
		t.Fatalf("rejected edit created decision tickets: %+v", tickets)
	}
}

func atomicEditFixture(acl, status string) editFixture {
	f := editFixture{
		id: "k_atomic", title: "Seed title", summary: "old summary text",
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
	return f
}

func seedChunklessKnowledge(t *testing.T, s *Service, id, acl, status string) domain.Knowledge {
	t.Helper()
	now := "2026-01-01T00:00:00Z"
	k := domain.Knowledge{
		ID: id, NodeID: "node_" + id, Title: "Seed title", Summary: "old summary text",
		ProjectID: "proj", KnowledgeDomain: "delivery", ACLPolicyID: acl,
		Status: status, Confidence: 0.4, SourceType: "manual", Version: 1,
		CreatedAt: now, UpdatedAt: now,
	}
	var evidence []domain.Evidence
	if status == "active" {
		k.Owner = "alice"
		k.Confidence = 0.9
		evidence = []domain.Evidence{{ID: id + "_ev", KnowledgeID: id, EvidenceType: "doc", RefPath: "doc://" + id, Quote: "seed quote"}}
	}
	if err := s.St.SaveKnowledgeBundle(context.Background(), k, nil, evidence, "seed"); err != nil {
		t.Fatalf("seed chunkless knowledge: %v", err)
	}
	return k
}

// TestEditFlowsRejectEmptyEmbedding proves every manual edit path refuses to
// persist or index a zero-length embedding: knowledge, version chain, chunks,
// wiki commits, review tickets and drafts all stay untouched.
func TestEditFlowsRejectEmptyEmbedding(t *testing.T) {
	for _, status := range []string{"active", "provisional"} {
		for _, tc := range editPersistenceFlows {
			t.Run(tc.name+"/"+status, func(t *testing.T) {
				s, st, acl := testService(t)
				fake := &recordingSearchBackend{}
				s.Search = fake
				k := seedEditableKnowledge(t, s, atomicEditFixture(acl, status))
				before := snapshotAtomicEditState(t, st, k.ID)

				s.Embedder = emptyEmbedder{}
				err := runEditFlow(t, s, k, tc.flow, "Edited title", "edited summary with empty embedding")
				if err == nil {
					t.Fatalf("%s accepted an empty embedding", tc.flow)
				}
				if !strings.Contains(strings.ToLower(err.Error()), "embedding") {
					t.Fatalf("%s error = %v, want an embedding error", tc.flow, err)
				}

				assertAtomicEditStateUnchanged(t, st, k.ID, before)
				if indexed := fake.chunks(); len(indexed) != 0 {
					t.Fatalf("%s indexed chunks despite empty embedding: %+v", tc.flow, indexed)
				}
				assertNoWikiCommit(t, s, k.NodeID)
				assertNoDecisionTickets(t, s)
				wantDrafts := 0
				if tc.flow == "apply_wiki_draft" {
					wantDrafts = 1
				}
				assertWikiDrafts(t, s, wantDrafts, "draft")
			})
		}
	}
}

// TestEditFlowsRollBackOnChunkUpdateFailure forces chunk 0's UPDATE to fail via
// a SQLite trigger. It proves the knowledge row, version row and chunk row are
// rolled back together, and that no index/wiki/review-ticket/draft side effect
// happens before the DB transaction commits.
func TestEditFlowsRollBackOnChunkUpdateFailure(t *testing.T) {
	for _, status := range []string{"active", "provisional"} {
		for _, tc := range editPersistenceFlows {
			t.Run(tc.name+"/"+status, func(t *testing.T) {
				s, st, acl := testService(t)
				fake := &recordingSearchBackend{}
				s.Search = fake
				k := seedEditableKnowledge(t, s, atomicEditFixture(acl, status))
				before := snapshotAtomicEditState(t, st, k.ID)
				installChunkUpdateFailureTrigger(t, st, k.ID+"_chunk0")

				err := runEditFlow(t, s, k, tc.flow, "Edited "+tc.name+" title", "edited summary for "+tc.name+" "+status)
				if err == nil {
					t.Fatalf("%s succeeded despite the forced chunk update failure", tc.flow)
				}
				if !strings.Contains(err.Error(), "forced chunk update failure") {
					t.Fatalf("%s error = %v, want the forced chunk update failure", tc.flow, err)
				}

				assertAtomicEditStateUnchanged(t, st, k.ID, before)
				if indexed := fake.chunks(); len(indexed) != 0 {
					t.Fatalf("%s indexed chunks before its DB transaction committed: %+v", tc.flow, indexed)
				}
				assertNoWikiCommit(t, s, k.NodeID)
				assertNoDecisionTickets(t, s)
				wantDrafts := 0
				if tc.flow == "apply_wiki_draft" {
					wantDrafts = 1
				}
				assertWikiDrafts(t, s, wantDrafts, "draft")
			})
		}
	}
}

// TestEditFlowsAllowMetadataOnlyEditWithoutChunks keeps the documented
// empty-chunks case working: an item with no chunk rows can still be edited,
// its version chain advances and the wiki/index side effects run after the DB
// commit.
func TestEditFlowsAllowMetadataOnlyEditWithoutChunks(t *testing.T) {
	for _, status := range []string{"active", "provisional"} {
		for _, tc := range editPersistenceFlows {
			t.Run(tc.name+"/"+status, func(t *testing.T) {
				ctx := context.Background()
				s, st, acl := testService(t)
				fake := &recordingSearchBackend{}
				s.Search = fake
				k := seedChunklessKnowledge(t, s, "k_chunkless", acl, status)
				newTitle := "Edited " + tc.name + " title"
				newSummary := "edited chunkless summary for " + tc.name + " " + status

				if err := runEditFlow(t, s, k, tc.flow, newTitle, newSummary); err != nil {
					t.Fatalf("%s: %v", tc.flow, err)
				}

				got, err := st.GetKnowledge(ctx, k.ID)
				if err != nil {
					t.Fatal(err)
				}
				if got.Summary != newSummary {
					t.Fatalf("summary = %q, want %q", got.Summary, newSummary)
				}
				wantTitle := newTitle
				if !tc.updatesTitle {
					wantTitle = k.Title
				}
				if got.Title != wantTitle {
					t.Fatalf("title = %q, want %q", got.Title, wantTitle)
				}
				if got.Version != k.Version+1 {
					t.Fatalf("version = %d, want %d", got.Version, k.Version+1)
				}
				if got.Status != status {
					t.Fatalf("status = %q, want %q", got.Status, status)
				}
				chunks, err := st.GetKnowledgeChunks(ctx, k.ID)
				if err != nil {
					t.Fatal(err)
				}
				if len(chunks) != 0 {
					t.Fatalf("metadata-only edit invented chunks: %+v", chunks)
				}
				assertKnowledgeVersionCount(t, st, k.ID, 2)
				if indexed := fake.chunks(); len(indexed) != 0 {
					t.Fatalf("metadata-only edit indexed chunks: %+v", indexed)
				}
				if s.Wiki != nil {
					// EditWikiContent preserves the version chain with a wiki
					// commit regardless of status; the other flows only publish
					// active knowledge.
					if status == "active" || tc.flow == "edit_wiki_content" {
						content, hash, err := s.Wiki.Read(k.NodeID)
						if err != nil {
							t.Fatalf("%s metadata-only edit did not publish wiki: %v", tc.flow, err)
						}
						if hash == "" || !strings.Contains(content, newSummary) {
							t.Fatalf("%s wiki content/hash missing the edit: hash=%q content=%q", tc.flow, hash, content)
						}
					} else {
						assertNoWikiCommit(t, s, k.NodeID)
					}
				}
			})
		}
	}
}

// TestEditWikiContentWritesWikiCommitAfterDBCommit is the happy-path counterpart
// to the rollback tests: once the DB transaction succeeds, EditWikiContent
// returns the git commit that matches the persisted knowledge and chunk rows.
func TestEditWikiContentWritesWikiCommitAfterDBCommit(t *testing.T) {
	ctx := context.Background()
	s, st, acl := testService(t)
	fake := &recordingSearchBackend{}
	s.Search = fake
	k := seedEditableKnowledge(t, s, atomicEditFixture(acl, "active"))

	edited, commit, err := s.EditWikiContent(ctx, k.NodeID, "Edited wiki title", "edited wiki summary", "admin")
	if err != nil {
		t.Fatal(err)
	}
	if s.Wiki != nil {
		if commit == "" {
			t.Fatal("expected a wiki commit hash after the DB transaction committed")
		}
		content, head, err := s.Wiki.Read(k.NodeID)
		if err != nil {
			t.Fatal(err)
		}
		if head != commit {
			t.Fatalf("wiki head = %q, want returned commit %q", head, commit)
		}
		if !strings.Contains(content, "Edited wiki title") || !strings.Contains(content, "edited wiki summary") {
			t.Fatalf("wiki content does not hold the edit: %q", content)
		}
	}
	got, err := st.GetKnowledge(ctx, k.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Title != edited.Title || got.Summary != edited.Summary || got.Version != k.Version+1 {
		t.Fatalf("persisted knowledge = %+v, want edited title/summary at version %d", got, k.Version+1)
	}
	assertEditedChunk(t, s, st, k.ID, "edited wiki summary", acl, 3, "doc-source")
	assertKnowledgeVersionCount(t, st, k.ID, 2)
	if indexed := fake.chunks(); len(indexed) != 1 || indexed[0].ID != k.ID+"_chunk0" || indexed[0].Text != "edited wiki summary" {
		t.Fatalf("active wiki edit did not index the edited chunk: %+v", indexed)
	}
}
