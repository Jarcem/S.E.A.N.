package service

import (
	"context"
	"errors"
	"fmt"
	"os"
	"reflect"
	"sort"
	"strings"
	"sync"
	"testing"

	"github.com/Jarcem/S.E.A.N/internal/backend"
	"github.com/Jarcem/S.E.A.N/internal/domain"
	"github.com/Jarcem/S.E.A.N/internal/store"
)

type fakeDoclingParser struct {
	mu  sync.Mutex
	res backend.ParseResult
	err error
}

func (f *fakeDoclingParser) Parse(ctx context.Context, path string) (backend.ParseResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.res, f.err
}

func (f *fakeDoclingParser) set(res backend.ParseResult) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.res = res
}

func pageItems(pages ...int) []backend.ParseItem {
	items := make([]backend.ParseItem, 0, len(pages))
	for _, p := range pages {
		items = append(items, backend.ParseItem{
			Page: p,
			Text: fmt.Sprintf("Page %d deployment gates require rollback rehearsal before release.", p),
		})
	}
	return items
}

func waitImportReady(t *testing.T, st *store.Store, jobID string) domain.SourceImportJob {
	t.Helper()
	ctx := context.Background()
	waitFor(t, "import job ready", func() bool {
		j, err := st.GetImportJob(ctx, jobID)
		return err == nil && (j.Status == "ready" || j.Status == "failed")
	})
	j, err := st.GetImportJob(ctx, jobID)
	if err != nil {
		t.Fatal(err)
	}
	if j.Status != "ready" {
		t.Fatalf("import job %s = %q (%s), want ready", jobID, j.Status, j.ErrorMessage)
	}
	return j
}

func knowledgeBySource(t *testing.T, st *store.Store, docID string) []domain.Knowledge {
	t.Helper()
	all, err := st.ListAllKnowledge(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	out := []domain.Knowledge{}
	for _, k := range all {
		if k.SourceDocumentID == docID {
			out = append(out, k)
		}
	}
	return out
}

func pagesByKnowledge(t *testing.T, st *store.Store, ks []domain.Knowledge) map[string]int {
	t.Helper()
	out := make(map[string]int, len(ks))
	for _, k := range ks {
		chunks, err := st.GetKnowledgeChunks(context.Background(), k.ID)
		if err != nil {
			t.Fatal(err)
		}
		if len(chunks) == 0 {
			t.Fatalf("knowledge %s has no chunks", k.ID)
		}
		// Multi-page imports carry one positive page per knowledge item.
		out[k.ID] = chunks[0].PageNo
	}
	return out
}

func idByPage(pages map[string]int) map[int]string {
	out := make(map[int]string, len(pages))
	for id, p := range pages {
		out[p] = id
	}
	return out
}

func allStructureEdges(t *testing.T, s *Service) []domain.ActivationEdge {
	t.Helper()
	edges, err := s.St.ListActivationEdges(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	out := []domain.ActivationEdge{}
	for _, e := range edges {
		if e.EdgeType == "explicit_link" && e.Source == "structure" {
			out = append(out, e)
		}
	}
	return out
}

func importAuditDetail(t *testing.T, st *store.Store, docID string) string {
	t.Helper()
	events, err := st.ListAudit(context.Background(), 500, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range events {
		if e.Action == "source_import" && e.ResourceID == docID && e.Decision == "allow" {
			return e.Detail
		}
	}
	return ""
}

func TestMultiPageDoclingImportCreatesPageKnowledgeAndStructureEdges(t *testing.T) {
	ctx := context.Background()
	s, st, acl := testService(t)
	fake := &fakeDoclingParser{}
	fake.set(backend.ParseResult{Text: "handbook text", Items: pageItems(1, 2, 3, 4, 5)})
	s.Parse = fake

	doc, job, err := s.StartSourceImport(ctx, SourceImportInput{
		Filename: "handbook.pdf", Data: []byte("%PDF-fake-handbook"),
		ProjectID: "proj", KnowledgeDomain: "delivery", ACLPolicyID: acl, Actor: "key:test",
	})
	if err != nil {
		t.Fatal(err)
	}
	waitImportReady(t, st, job.ID)
	if _, err := os.Stat(doc.RawFileRef); err != nil {
		t.Fatalf("raw source file should remain by default: %v", err)
	}

	ks := knowledgeBySource(t, st, doc.ID)
	if len(ks) != 5 {
		t.Fatalf("multi-page import knowledge rows = %d, want 5: %+v", len(ks), ks)
	}
	sort.Slice(ks, func(i, j int) bool {
		ci, _ := st.GetKnowledgeChunks(ctx, ks[i].ID)
		cj, _ := st.GetKnowledgeChunks(ctx, ks[j].ID)
		return ci[0].PageNo < cj[0].PageNo
	})
	for i, k := range ks {
		page := i + 1
		wantTitle := fmt.Sprintf("handbook.pdf · P%d", page)
		if k.Title != wantTitle {
			t.Fatalf("knowledge page %d title = %q, want %q", page, k.Title, wantTitle)
		}
		if k.SourceType != "rag" || k.Status != "active" || k.ProjectID != "proj" || k.KnowledgeDomain != "delivery" || k.ACLPolicyID != acl || k.SourceDocumentID != doc.ID {
			t.Fatalf("knowledge page %d metadata = %+v", page, k)
		}
		chunks, err := st.GetKnowledgeChunks(ctx, k.ID)
		if err != nil || len(chunks) != 1 {
			t.Fatalf("knowledge page %d chunks = %+v err=%v, want 1", page, chunks, err)
		}
		if chunks[0].PageNo != page || chunks[0].SourceDocID != doc.ID || chunks[0].ACLPolicyID != acl {
			t.Fatalf("knowledge page %d chunk = %+v", page, chunks[0])
		}
		evs, err := st.GetEvidenceForKnowledge(ctx, k.ID)
		if err != nil || len(evs) != 1 {
			t.Fatalf("knowledge page %d evidence = %+v err=%v, want 1", page, evs, err)
		}
		ev := evs[0]
		if ev.ChunkID != chunks[0].ID || ev.SourceDocumentID != doc.ID || ev.PageNo != page || ev.Quote != chunks[0].Content {
			t.Fatalf("knowledge page %d evidence chain = %+v (chunk=%+v)", page, ev, chunks[0])
		}
		if ev.Verification != VerificationVerifiedChunk || ev.VerifiedAt == "" || ev.ContentHash != evidenceHashForQuote(ev.Quote) {
			t.Fatalf("knowledge page %d evidence not server-verified: %+v", page, ev)
		}
	}
	if detail := importAuditDetail(t, st, doc.ID); detail == "" {
		t.Fatal("source_import audit detail missing")
	} else {
		for _, k := range ks {
			if !strings.Contains(detail, k.ID) {
				t.Fatalf("source_import audit detail %q does not list knowledge id %s", detail, k.ID)
			}
		}
	}

	// Adjacent pages get symmetric explicit_link/source=structure edges of 0.6;
	// non-adjacent pages are not connected.
	idByPage := idByPage(pagesByKnowledge(t, st, ks))
	wantEdges := map[string]float64{}
	for p := 1; p < 5; p++ {
		wantEdges[idByPage[p]+"->"+idByPage[p+1]] = 0.6
		wantEdges[idByPage[p+1]+"->"+idByPage[p]] = 0.6
	}
	edges := allStructureEdges(t, s)
	if len(edges) != len(wantEdges) {
		t.Fatalf("structure edges = %d, want %d: %+v", len(edges), len(wantEdges), edges)
	}
	degree := map[string]int{}
	members := map[string]bool{}
	for _, k := range ks {
		members[k.ID] = true
	}
	for _, e := range edges {
		key := e.SrcID + "->" + e.DstID
		wantWeight, ok := wantEdges[key]
		if !ok {
			t.Fatalf("unexpected structure edge %s: %+v", key, e)
		}
		if e.Weight != wantWeight {
			t.Fatalf("structure edge %s weight = %v, want %v", key, e.Weight, wantWeight)
		}
		if !members[e.SrcID] || !members[e.DstID] {
			t.Fatalf("structure edge %s has non-member endpoint: %+v", key, e)
		}
		degree[e.SrcID]++
		if degree[e.SrcID] > structureEdgeCap {
			t.Fatalf("node %s structure degree = %d, want <= %d", e.SrcID, degree[e.SrcID], structureEdgeCap)
		}
	}
	if _, dup := degree[ks[0].ID]; !dup {
		t.Fatalf("expected first page to have structure edges: %v", degree)
	}

	// Search returns all imported pages, and include_evidence exposes the
	// persisted verification fields.
	resp, err := s.SearchKnowledge(ctx, "deployment gates rollback rehearsal", SearchOptions{TopK: 10, IncludeEvidence: true}, []string{acl})
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, item := range resp.Results {
		seen[item.KnowledgeID] = true
		if len(item.Evidence) != 1 {
			t.Fatalf("search item %s evidence = %+v, want 1", item.KnowledgeID, item.Evidence)
		}
		ev := item.Evidence[0]
		if ev.Verification != VerificationVerifiedChunk || ev.SourceDocumentID != doc.ID || ev.VerifiedAt == "" || ev.ContentHash == "" || ev.ChunkID == "" {
			t.Fatalf("search item %s evidence chain = %+v", item.KnowledgeID, ev)
		}
	}
	for _, k := range ks {
		if !seen[k.ID] {
			t.Fatalf("search did not return imported page %s (%s): %+v", k.ID, k.Title, resp.Results)
		}
	}
}

func TestSinglePageDoclingImportKeepsSingleKnowledge(t *testing.T) {
	ctx := context.Background()
	s, st, acl := testService(t)
	fake := &fakeDoclingParser{}
	// Two Docling items on the same positive page must still produce one
	// knowledge row (the legacy single-knowledge shape).
	fake.set(backend.ParseResult{Items: []backend.ParseItem{
		{Page: 1, Text: "Single page first section about release gates."},
		{Page: 1, Text: "Single page second section about rollback rehearsal."},
	}})
	s.Parse = fake
	doc, job, err := s.StartSourceImport(ctx, SourceImportInput{
		Filename: "guide.pdf", Data: []byte("%PDF-fake-guide"),
		ProjectID: "proj", KnowledgeDomain: "delivery", ACLPolicyID: acl, Actor: "key:test",
	})
	if err != nil {
		t.Fatal(err)
	}
	waitImportReady(t, st, job.ID)
	ks := knowledgeBySource(t, st, doc.ID)
	if len(ks) != 1 {
		t.Fatalf("single-page import knowledge rows = %d, want 1: %+v", len(ks), ks)
	}
	k := ks[0]
	if k.Title != "guide" {
		t.Fatalf("single-page title = %q, want legacy base title %q", k.Title, "guide")
	}
	if strings.Contains(k.Title, "· P") {
		t.Fatalf("single-page title should not carry a page suffix: %q", k.Title)
	}
	chunks, err := st.GetKnowledgeChunks(ctx, k.ID)
	if err != nil || len(chunks) != 2 {
		t.Fatalf("single-page chunks = %+v err=%v, want 2", chunks, err)
	}
	evs, err := st.GetEvidenceForKnowledge(ctx, k.ID)
	if err != nil || len(evs) != 2 {
		t.Fatalf("single-page evidence = %+v err=%v, want 2", evs, err)
	}
	chunkByID := map[string]domain.KnowledgeChunk{}
	for i := range chunks {
		if chunks[i].PageNo != 1 || chunks[i].SourceDocID != doc.ID {
			t.Fatalf("chunk %d metadata = %+v", i, chunks[i])
		}
		chunkByID[chunks[i].ID] = chunks[i]
	}
	// Evidence rows are ordered by their random id, not chunk_index; match by
	// chunk id and verify every chunk has exactly one verified evidence row.
	for i := range evs {
		ch, ok := chunkByID[evs[i].ChunkID]
		if !ok {
			t.Fatalf("evidence %d references unknown chunk: %+v", i, evs[i])
		}
		if evs[i].Verification != VerificationVerifiedChunk || evs[i].SourceDocumentID != doc.ID || evs[i].PageNo != 1 || evs[i].Quote != ch.Content {
			t.Fatalf("evidence %d not server-verified: %+v", i, evs[i])
		}
	}
	if edges := allStructureEdges(t, s); len(edges) != 0 {
		t.Fatalf("single-page import created structure edges: %+v", edges)
	}
	if detail := importAuditDetail(t, st, doc.ID); !strings.Contains(detail, k.ID) {
		t.Fatalf("source_import audit detail %q missing knowledge id %s", detail, k.ID)
	}
}

func TestMultiPageReimportCleansStaleKnowledgeAndEdgesIdempotently(t *testing.T) {
	ctx := context.Background()
	s, st, acl := testService(t)
	fake := &fakeDoclingParser{}
	fake.set(backend.ParseResult{Items: pageItems(1, 2, 3)})
	s.Parse = fake
	doc, job, err := s.StartSourceImport(ctx, SourceImportInput{
		Filename: "handbook.pdf", Data: []byte("%PDF-fake-handbook"),
		ProjectID: "proj", KnowledgeDomain: "delivery", ACLPolicyID: acl, Actor: "key:test",
	})
	if err != nil {
		t.Fatal(err)
	}
	waitImportReady(t, st, job.ID)
	oldKs := knowledgeBySource(t, st, doc.ID)
	if len(oldKs) != 3 {
		t.Fatalf("first import rows = %d, want 3", len(oldKs))
	}
	oldIDs := map[string]bool{}
	for _, k := range oldKs {
		oldIDs[k.ID] = true
	}
	if edges := allStructureEdges(t, s); len(edges) != 4 {
		t.Fatalf("first import structure edges = %d, want 4", len(edges))
	}

	// Re-import with pages 1, 2, 4: page 3 disappears and page 4 is
	// non-adjacent to page 2, so only 1<->2 structure edges may remain.
	fake.set(backend.ParseResult{Items: pageItems(1, 2, 4)})
	rejob, err := s.ReindexSource(ctx, doc.ID, "key:test")
	if err != nil {
		t.Fatal(err)
	}
	waitImportReady(t, st, rejob.ID)

	newKs := knowledgeBySource(t, st, doc.ID)
	if len(newKs) != 3 {
		t.Fatalf("re-import rows = %d, want 3", len(newKs))
	}
	for _, k := range newKs {
		if oldIDs[k.ID] {
			t.Fatalf("re-import reused old knowledge id %s", k.ID)
		}
	}
	for oldID := range oldIDs {
		if _, err := st.GetKnowledge(ctx, oldID); !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("old knowledge %s still exists after re-import: err=%v", oldID, err)
		}
	}
	edges, err := s.St.ListActivationEdges(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range edges {
		if oldIDs[e.SrcID] || oldIDs[e.DstID] {
			t.Fatalf("stale edge still references removed knowledge: %+v", e)
		}
	}
	pages := pagesByKnowledge(t, st, newKs)
	byPage := idByPage(pages)
	structEdges := allStructureEdges(t, s)
	wantPair := map[string]float64{
		byPage[1] + "->" + byPage[2]: 0.6,
		byPage[2] + "->" + byPage[1]: 0.6,
	}
	if len(structEdges) != 2 {
		t.Fatalf("re-import structure edges = %d, want 2 (1<->2 only): %+v", len(structEdges), structEdges)
	}
	for _, e := range structEdges {
		w, ok := wantPair[e.SrcID+"->"+e.DstID]
		if !ok || e.Weight != w {
			t.Fatalf("unexpected re-import structure edge: %+v", e)
		}
	}
	if detail := importAuditDetail(t, st, doc.ID); detail == "" {
		t.Fatal("re-import audit detail missing")
	} else {
		for _, k := range newKs {
			if !strings.Contains(detail, k.ID) {
				t.Fatalf("re-import audit detail %q missing knowledge id %s", detail, k.ID)
			}
		}
	}

	// A second identical re-import rebuilds the same structure-edge pattern
	// (no duplicated rows, same adjacency/weights).
	secondJob, err := s.ReindexSource(ctx, doc.ID, "key:test")
	if err != nil {
		t.Fatal(err)
	}
	waitImportReady(t, st, secondJob.ID)
	secondKs := knowledgeBySource(t, st, doc.ID)
	if len(secondKs) != 3 {
		t.Fatalf("second re-import rows = %d, want 3", len(secondKs))
	}
	secondPages := pagesByKnowledge(t, st, secondKs)
	secondByPage := idByPage(secondPages)
	secondStruct := allStructureEdges(t, s)
	secondPairs := map[string]float64{}
	for _, e := range secondStruct {
		secondPairs[fmt.Sprintf("%d->%d", secondPages[e.SrcID], secondPages[e.DstID])] = e.Weight
	}
	wantPairs := map[string]float64{"1->2": 0.6, "2->1": 0.6}
	if !reflect.DeepEqual(secondPairs, wantPairs) {
		t.Fatalf("second re-import structure edges = %v, want %v", secondPairs, wantPairs)
	}
	if secondByPage[1] == byPage[1] {
		t.Fatal("second re-import unexpectedly reused page knowledge id")
	}
}

func TestMultiPageStructureEdgesDoNotCrossACLs(t *testing.T) {
	ctx := context.Background()
	s, st, aclA := testService(t)
	aclB := createSecondACL(t, st, "import-structure-acl-b")
	fake := &fakeDoclingParser{}
	s.Parse = fake

	fake.set(backend.ParseResult{Text: "alpha doc", Items: []backend.ParseItem{
		{Page: 1, Text: "Alpha page one deployment guidance."},
		{Page: 2, Text: "Alpha page two rollback guidance."},
	}})
	docA, jobA, err := s.StartSourceImport(ctx, SourceImportInput{
		Filename: "alpha.pdf", Data: []byte("%PDF-alpha"),
		ProjectID: "proj", KnowledgeDomain: "delivery", ACLPolicyID: aclA, Actor: "key:test",
	})
	if err != nil {
		t.Fatal(err)
	}
	waitImportReady(t, st, jobA.ID)

	fake.set(backend.ParseResult{Text: "beta doc", Items: []backend.ParseItem{
		{Page: 1, Text: "Beta page one deployment guidance."},
		{Page: 2, Text: "Beta page two rollback guidance."},
	}})
	docB, jobB, err := s.StartSourceImport(ctx, SourceImportInput{
		Filename: "beta.pdf", Data: []byte("%PDF-beta"),
		ProjectID: "proj", KnowledgeDomain: "delivery", ACLPolicyID: aclB, Actor: "key:test",
	})
	if err != nil {
		t.Fatal(err)
	}
	waitImportReady(t, st, jobB.ID)

	ksA := knowledgeBySource(t, st, docA.ID)
	ksB := knowledgeBySource(t, st, docB.ID)
	if len(ksA) != 2 || len(ksB) != 2 {
		t.Fatalf("imported rows A/B = %d/%d, want 2/2", len(ksA), len(ksB))
	}
	aclOf := map[string]string{}
	for _, k := range ksA {
		aclOf[k.ID] = aclA
	}
	for _, k := range ksB {
		aclOf[k.ID] = aclB
	}
	structEdges := allStructureEdges(t, s)
	if len(structEdges) != 4 {
		t.Fatalf("structure edges = %d, want 4 (two pages each ACL): %+v", len(structEdges), structEdges)
	}
	for _, e := range structEdges {
		as, aok := aclOf[e.SrcID]
		bs, bok := aclOf[e.DstID]
		if !aok || !bok {
			t.Fatalf("structure edge has unknown endpoint: %+v", e)
		}
		if as != bs {
			t.Fatalf("structure edge crossed ACLs: src=%s dst=%s", as, bs)
		}
	}

	// Even a (legacy/corrupt) knowledge row in ACL B sharing ACL A's
	// source_document_id must never gain structure edges to ACL A members.
	seedGraphKnowledge(t, s, "k_cross_acl_probe", aclB, docA.ID, "active", []int{2}, "cross acl probe")
	probe, err := st.GetKnowledge(ctx, "k_cross_acl_probe")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.connectStructureEdges(ctx, probe); err != nil {
		t.Fatal(err)
	}
	for _, e := range allStructureEdges(t, s) {
		if e.SrcID == probe.ID || e.DstID == probe.ID {
			t.Fatalf("cross-ACL structure edge created for probe: %+v", e)
		}
	}
}
