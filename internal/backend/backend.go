// Package backend defines the M1 storage/processing boundaries consumed by the service layer.
package backend

import "context"

// ParseResult is the normalized output of the Docling worker.
type ParseResult struct {
	Text     string
	MIME     string
	Items    []ParseItem
	Metadata map[string]any
}

// ParseItem is one page/table/audio segment extracted by Docling. Locator keeps
// page, cell range or time-range evidence coordinates as string values.
type ParseItem struct {
	Page    int
	Text    string
	Locator map[string]any
}

// IndexChunk is a chunk that must be indexed in LanceDB and persisted in SQL.
type IndexChunk struct {
	ID          string
	KnowledgeID string
	Text        string
	Embedding   []float64
	ACLPolicyID string
	Page        int
	Metadata    map[string]any
}

// SearchQuery is a hybrid retrieval request.
type SearchQuery struct {
	Text         string
	Vector       []float64
	TopK         int
	ACLPolicyIDs []string
}

// SearchHit is one LanceDB hit.
type SearchHit struct {
	ID          string
	KnowledgeID string
	Text        string
	Score       float64
	VectorScore float64
	BM25Score   float64
	Metadata    map[string]any
}

// ParseBackend abstracts Docling document extraction.
type ParseBackend interface {
	Parse(ctx context.Context, path string) (ParseResult, error)
}

// SearchBackend abstracts LanceDB hybrid indexing and retrieval.
type SearchBackend interface {
	Index(ctx context.Context, chunks []IndexChunk) error
	Search(ctx context.Context, query SearchQuery) ([]SearchHit, error)
	DeleteKnowledge(ctx context.Context, knowledgeIDs []string) error
	Health(ctx context.Context) error
}
