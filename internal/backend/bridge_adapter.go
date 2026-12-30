package backend

import (
	"context"

	"github.com/Jarcem/SEAN/internal/bridge"
)

// BridgeParse adapts the local Docling/LanceDB worker to ParseBackend.
type BridgeParse struct{ c *bridge.Client }

// NewBridgeParse returns a ParseBackend for the worker at addr (empty = default URL).
func NewBridgeParse(addr string) *BridgeParse { return &BridgeParse{c: bridge.NewClient(addr)} }

func (b *BridgeParse) Parse(ctx context.Context, path string) (ParseResult, error) {
	r, err := b.c.Parse(ctx, path)
	if err != nil {
		return ParseResult{}, err
	}
	items := make([]ParseItem, 0, len(r.Items))
	for _, it := range r.Items {
		items = append(items, ParseItem{Page: it.Page, Text: it.Text, Locator: it.Locator})
	}
	return ParseResult{Text: r.Text, MIME: r.MIME, Items: items, Metadata: r.Metadata}, nil
}

// BridgeSearch adapts the local Docling/LanceDB worker to SearchBackend.
type BridgeSearch struct{ c *bridge.Client }

// NewBridgeSearch returns a SearchBackend for the worker at addr (empty = default URL).
func NewBridgeSearch(addr string) *BridgeSearch { return &BridgeSearch{c: bridge.NewClient(addr)} }

func (b *BridgeSearch) Index(ctx context.Context, chunks []IndexChunk) error {
	out := make([]bridge.IndexChunk, 0, len(chunks))
	for _, c := range chunks {
		out = append(out, bridge.IndexChunk{ID: c.ID, KnowledgeID: c.KnowledgeID, Text: c.Text, Embedding: c.Embedding, ACLPolicyID: c.ACLPolicyID, Page: c.Page, Metadata: c.Metadata})
	}
	return b.c.Index(ctx, out)
}

// IndexWithReplace indexes chunks and removes stale chunks for the supplied
// knowledge ids in the worker's single merge_insert commit.
func (b *BridgeSearch) IndexWithReplace(ctx context.Context, chunks []IndexChunk, replaceKnowledgeIDs []string) (IndexResult, error) {
	out := make([]bridge.IndexChunk, 0, len(chunks))
	for _, c := range chunks {
		out = append(out, bridge.IndexChunk{ID: c.ID, KnowledgeID: c.KnowledgeID, Text: c.Text, Embedding: c.Embedding, ACLPolicyID: c.ACLPolicyID, Page: c.Page, Metadata: c.Metadata})
	}
	res, err := b.c.ReplaceIndex(ctx, out, replaceKnowledgeIDs)
	if err != nil {
		return IndexResult{}, err
	}
	return IndexResult{
		Indexed:              res.Indexed,
		Version:              res.Version,
		ReplacedKnowledgeIDs: res.ReplacedKnowledgeIDs,
		RemovedChunks:        res.RemovedChunks,
	}, nil
}

// Maintain starts an asynchronous worker maintenance job and returns its job id.
func (b *BridgeSearch) Maintain(ctx context.Context, req MaintenanceRequest) (string, error) {
	cleanup := req.CleanupOlderThanSeconds
	resp, err := b.c.Maintain(ctx, bridge.MaintainRequest{
		CleanupOlderThanSeconds: &cleanup,
		DeleteUnverified:        req.DeleteUnverified,
		Compact:                 req.Compact,
	})
	if err != nil {
		return "", err
	}
	return resp.JobID, nil
}

// Stats fetches table/index/maintenance statistics from the worker.
func (b *BridgeSearch) Stats(ctx context.Context) (VectorStats, error) {
	res, err := b.c.Stats(ctx)
	if err != nil {
		return VectorStats{}, err
	}
	indices := append([]string(nil), res.Indices...)
	return VectorStats{
		Version:        res.Version,
		Rows:           res.Rows,
		DeletedRows:    res.DeletedRows,
		Fragments:      res.Fragments,
		SmallFragments: res.SmallFragments,
		TotalBytes:     res.TotalBytes,
		Indices:        indices,
		FTSReady:       res.FTSReady,
		LastMaintenance: MaintenanceStatus{
			At:    res.LastMaintenance.At,
			OK:    res.LastMaintenance.OK,
			Error: res.LastMaintenance.Error,
		},
		MaintenanceJobID:        res.MaintenanceJobID,
		MaintenanceJobStatus:    res.MaintenanceJobStatus,
		MaintenanceJobStartedAt: res.MaintenanceJobStartedAt,
		Error:                   res.Error,
	}, nil
}

func (b *BridgeSearch) Search(ctx context.Context, query SearchQuery) ([]SearchHit, error) {
	resp, err := b.c.Search(ctx, bridge.SearchRequest{Query: query.Text, TopK: query.TopK, Vector: query.Vector, ACLPolicyIDs: query.ACLPolicyIDs})
	if err != nil {
		return nil, err
	}
	hits := make([]SearchHit, 0, len(resp.Results))
	for _, h := range resp.Results {
		hits = append(hits, SearchHit{ID: h.ID, KnowledgeID: h.KnowledgeID, Text: h.Text, Score: h.Score, VectorScore: h.VectorScore, BM25Score: h.BM25Score, Metadata: h.Metadata})
	}
	return hits, nil
}

func (b *BridgeSearch) DeleteKnowledge(ctx context.Context, knowledgeIDs []string) error {
	return b.c.DeleteKnowledge(ctx, knowledgeIDs)
}

func (b *BridgeSearch) Health(ctx context.Context) error { return b.c.Health(ctx) }

var (
	_ ReplacingIndexer   = (*BridgeSearch)(nil)
	_ MaintenanceBackend = (*BridgeSearch)(nil)
)
