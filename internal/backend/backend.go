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

// IndexResult reports the outcome of one index write. ReplacedKnowledgeIDs
// echoes the knowledge ids whose complete chunk set was supplied;
// RemovedChunks counts stale rows deleted in the same commit.
type IndexResult struct {
	Indexed              int      `json:"indexed"`
	Version              int64    `json:"version"`
	ReplacedKnowledgeIDs []string `json:"replaced_knowledge_ids,omitempty"`
	RemovedChunks        int      `json:"removed_chunks"`
}

// ReplacingIndexer is the optional extension of SearchBackend used by callers
// that hold the complete chunk set of a knowledge item (import, reconcile,
// version rollback). Delete+add and stale-chunk removal happen in one
// merge_insert commit. Backends that do not implement it keep using Index.
type ReplacingIndexer interface {
	IndexWithReplace(ctx context.Context, chunks []IndexChunk, replaceKnowledgeIDs []string) (IndexResult, error)
}

// MaintenanceStatus is the worker's record of its last maintenance run.
type MaintenanceStatus struct {
	At    string `json:"at"`
	OK    bool   `json:"ok"`
	Error string `json:"error,omitempty"`
}

// VectorStats is the worker /stats snapshot used by maintenance polling and
// monitoring. It is read from table metadata (no recursive directory scan).
type VectorStats struct {
	Version         int64             `json:"version"`
	Rows            int64             `json:"rows"`
	DeletedRows     int64             `json:"deleted_rows"`
	Fragments       int64             `json:"fragments"`
	SmallFragments  int64             `json:"small_fragments"`
	TotalBytes      int64             `json:"total_bytes"`
	Indices         []string          `json:"indices"`
	FTSReady        bool              `json:"fts_ready"`
	LastMaintenance MaintenanceStatus `json:"last_maintenance"`
	// MaintenanceJobID/Status/StartedAt describe the worker's process-local
	// maintenance job. They let the service detect a stale persisted job id
	// after a worker restart and start a fresh maintenance request instead of
	// polling a job that no longer exists.
	MaintenanceJobID        string `json:"maintenance_job_id,omitempty"`
	MaintenanceJobStatus    string `json:"maintenance_job_status,omitempty"`
	MaintenanceJobStartedAt string `json:"maintenance_job_started_at,omitempty"`
	Error                   string `json:"error,omitempty"`
}

// MaintenanceRequest is the worker /maintain request body.
// CleanupOlderThanSeconds == 0 is an explicit full cleanup and must only be
// requested for an offline/stop-write maintenance window.
type MaintenanceRequest struct {
	CleanupOlderThanSeconds int  `json:"cleanup_older_than_seconds"`
	DeleteUnverified        bool `json:"delete_unverified"`
	Compact                 bool `json:"compact"`
}

// MaintenanceBackend is the optional extension of SearchBackend implemented by
// the LanceDB bridge worker. Embedded/null backends do not implement it, so
// maintenance jobs become no-ops without changing SearchBackend itself.
type MaintenanceBackend interface {
	Maintain(ctx context.Context, req MaintenanceRequest) (string, error)
	Stats(ctx context.Context) (VectorStats, error)
}
