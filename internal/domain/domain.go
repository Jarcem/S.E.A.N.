// Package domain contains SEAN's core persisted data types.
package domain

import "time"

// Timestamp is stored as UTC RFC3339 text so SQLite and PostgreSQL share one schema.
func Now() string { return time.Now().UTC().Format(time.RFC3339Nano) }

type ACLPolicy struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	CreatedAt   string `json:"created_at"`
}

type APIKey struct {
	ID          string   `json:"id"`
	KeyHash     string   `json:"-"`
	Name        string   `json:"name"`
	Owner       string   `json:"owner,omitempty"`
	Role        string   `json:"role"`
	ACLPolicyID string   `json:"acl_policy_id"`
	Status      string   `json:"status"`
	Scopes      []string `json:"scopes"`
	CreatedAt   string   `json:"created_at"`
	ExpiresAt   *string  `json:"expires_at,omitempty"`
	LastUsedAt  *string  `json:"last_used_at,omitempty"`
}

// RoleBinding is one dynamic role_binding row. Subject is a Casbin subject
// ("key:<id>" or "user:<id>"); ACLPolicyID is the acl_policy_id the role is
// granted in, with "" meaning the global wildcard domain ("*"), i.e. the role
// applies to every ACL domain. The table has no timestamp columns.
type RoleBinding struct {
	ID          string `json:"id"`
	Subject     string `json:"subject"`
	Role        string `json:"role"`
	ACLPolicyID string `json:"acl_policy_id"`
}

type SourceDocument struct {
	ID               string `json:"id"`
	OriginalFilename string `json:"original_filename"`
	SourceURL        string `json:"source_url,omitempty"`
	SourceType       string `json:"source_type"`
	ContentHash      string `json:"content_hash"`
	MimeType         string `json:"mime_type"`
	SizeBytes        int64  `json:"size_bytes"`
	RawFileRef       string `json:"raw_file_ref"`
	ProjectID        string `json:"project_id"`
	KnowledgeDomain  string `json:"knowledge_domain"`
	ACLPolicyID      string `json:"acl_policy_id"`
	Status           string `json:"status"`
	CreatedBy        string `json:"created_by"`
	CreatedAt        string `json:"created_at"`
	UpdatedAt        string `json:"updated_at"`
}

type SourceImportJob struct {
	ID               string  `json:"id"`
	SourceDocumentID string  `json:"source_document_id"`
	Status           string  `json:"status"`
	Attempt          int     `json:"attempt"`
	ErrorMessage     string  `json:"error_message,omitempty"`
	TriggeredBy      string  `json:"triggered_by"`
	CreatedAt        string  `json:"created_at"`
	StartedAt        *string `json:"started_at,omitempty"`
	FinishedAt       *string `json:"finished_at,omitempty"`
}

type Knowledge struct {
	ID               string  `json:"id"`
	NodeID           string  `json:"node_id"`
	Title            string  `json:"title"`
	Summary          string  `json:"summary"`
	ProjectID        string  `json:"project_id"`
	KnowledgeDomain  string  `json:"knowledge_domain"`
	PostID           string  `json:"post_id,omitempty"`
	ACLPolicyID      string  `json:"acl_policy_id"`
	Status           string  `json:"status"`
	Confidence       float64 `json:"confidence"`
	SourceType       string  `json:"source_type"`
	SourceDocumentID string  `json:"source_document_id,omitempty"`
	ValidFrom        *string `json:"valid_from,omitempty"`
	ValidTo          *string `json:"valid_to,omitempty"`
	Version          int     `json:"version"`
	Owner            string  `json:"owner,omitempty"`
	SourceSessionID  string  `json:"source_session_id,omitempty"`
	ObservationUntil *string `json:"observation_until,omitempty"`
	CreatedAt        string  `json:"created_at"`
	UpdatedAt        string  `json:"updated_at"`
}

type KnowledgeChunk struct {
	ID          string    `json:"id"`
	KnowledgeID string    `json:"knowledge_id"`
	ChunkIndex  int       `json:"chunk_index"`
	Content     string    `json:"content"`
	ContentHash string    `json:"content_hash"`
	Embedding   []float32 `json:"-"`
	ACLPolicyID string    `json:"acl_policy_id"`
	PageNo      int       `json:"page_no,omitempty"`
	SourceDocID string    `json:"source_doc_id,omitempty"`
}

type Evidence struct {
	ID               string `json:"id"`
	KnowledgeID      string `json:"knowledge_id"`
	ChunkID          string `json:"chunk_id,omitempty"`
	EvidenceType     string `json:"evidence_type"`
	RefPath          string `json:"ref_path,omitempty"`
	PageNo           int    `json:"page_no,omitempty"`
	Quote            string `json:"quote,omitempty"`
	SourceDocumentID string `json:"source_document_id,omitempty"`
	ContentHash      string `json:"content_hash,omitempty"`
	Verification     string `json:"verification,omitempty"`
	VerifiedAt       string `json:"verified_at,omitempty"`
}

type KnowledgeVersion struct {
	ID          string `json:"id"`
	KnowledgeID string `json:"knowledge_id"`
	Version     int    `json:"version"`
	Title       string `json:"title"`
	Summary     string `json:"summary"`
	ContentHash string `json:"content_hash"`
	Status      string `json:"status"`
	CreatedBy   string `json:"created_by,omitempty"`
	CreatedAt   string `json:"created_at"`
}

type TurnConclusion struct {
	ID               string   `json:"id"`
	SessionID        string   `json:"session_id"`
	TurnSeq          int      `json:"turn_seq"`
	ConclusionDigest string   `json:"conclusion_digest"`
	Content          string   `json:"content,omitempty"`
	ContentRef       string   `json:"content_ref,omitempty"`
	ContentHash      string   `json:"content_hash"`
	ProjectID        string   `json:"project_id,omitempty"`
	KnowledgeDomain  string   `json:"knowledge_domain,omitempty"`
	PostID           string   `json:"post_id,omitempty"`
	ACLPolicyID      string   `json:"acl_policy_id"`
	ToolCallSummary  string   `json:"tool_call_summary,omitempty"`
	ArtifactRefs     []string `json:"artifact_refs,omitempty"`
	Status           string   `json:"status"`
	CreatedAt        string   `json:"created_at"`
}

// SessionState tracks the distillation watermark for one agent session.
type SessionState struct {
	SessionID         string `json:"session_id"`
	LastDistilledTurn int    `json:"last_distilled_turn"`
	UpdatedAt         string `json:"updated_at"`
}

type DistillationTask struct {
	ID           string `json:"id"`
	SessionID    string `json:"session_id"`
	TurnSeq      int    `json:"turn_seq"`
	APIKeyID     string `json:"api_key_id"`
	ACLPolicyID  string `json:"acl_policy_id"`
	Status       string `json:"status"`
	Attempt      int    `json:"attempt"`
	ErrorMessage string `json:"error_message,omitempty"`
	CreatedAt    string `json:"created_at"`
	UpdatedAt    string `json:"updated_at"`
}

type ActivationEdge struct {
	ID        string  `json:"id"`
	SrcID     string  `json:"src_id"`
	DstID     string  `json:"dst_id"`
	EdgeType  string  `json:"edge_type"`
	Weight    float64 `json:"weight"`
	Source    string  `json:"source"`
	UpdatedAt string  `json:"updated_at"`
}

type AuditEvent struct {
	ID           string `json:"id"`
	TS           string `json:"ts"`
	Actor        string `json:"actor"`
	ActorType    string `json:"actor_type"`
	Action       string `json:"action"`
	ResourceType string `json:"resource_type,omitempty"`
	ResourceID   string `json:"resource_id,omitempty"`
	ACLPolicyID  string `json:"acl_policy_id,omitempty"`
	Decision     string `json:"decision,omitempty"`
	Detail       string `json:"detail,omitempty"`
	IP           string `json:"ip,omitempty"`
}

type AuditPage struct {
	Items []AuditEvent `json:"items"`
	Next  string       `json:"next_cursor,omitempty"`
}

// DecisionTicket is a human-review request created when the automatic quality
// gate cannot publish a knowledge candidate on its own.
// ActivationTrace records one SNN activation run for observability.
type ActivationTrace struct {
	ID              string `json:"id"`
	TraceID         string `json:"trace_id"`
	Query           string `json:"query"`
	ProjectID       string `json:"project_id,omitempty"`
	KnowledgeDomain string `json:"knowledge_domain,omitempty"`
	SeedIDs         string `json:"seed_ids"`
	LitIDs          string `json:"lit_ids"`
	Params          string `json:"params"`
	Path            string `json:"path"`
	DurationMS      int64  `json:"duration_ms"`
	WeightVersion   int    `json:"weight_version"`
	CreatedAt       string `json:"created_at"`
}

// ActivationCooccurrence is a pending Hebbian co-activation signal for an
// unordered knowledge pair. Pending is consumed by activation maintenance.
type ActivationCooccurrence struct {
	SrcID      string `json:"src_id"`
	DstID      string `json:"dst_id"`
	Pending    int    `json:"pending"`
	LastSeenAt string `json:"last_seen_at"`
}

// KnowledgeConflict records a conflict between a candidate knowledge item and an
// existing one (R-03 governance). Open conflicts block auto-publish until resolved.
// KnowledgeClassification records one project/knowledge_domain assignment
// decision (LLM auto, human correction, or default) for a knowledge item.
type KnowledgeClassification struct {
	ID              string  `json:"id"`
	KnowledgeID     string  `json:"knowledge_id"`
	ProjectID       string  `json:"project_id"`
	KnowledgeDomain string  `json:"knowledge_domain"`
	Source          string  `json:"source"`
	Confidence      float64 `json:"confidence"`
	Reason          string  `json:"reason,omitempty"`
	ChangedBy       string  `json:"changed_by,omitempty"`
	CreatedAt       string  `json:"created_at"`
}

// WikiDraft is one pending LLM-Wiki patch draft (Wiki-M draft/formal area).
type WikiDraft struct {
	ID          string `json:"id"`
	KnowledgeID string `json:"knowledge_id"`
	NodeID      string `json:"node_id"`
	Content     string `json:"content"`
	BaseCommit  string `json:"base_commit,omitempty"`
	Status      string `json:"status"`
	RunID       string `json:"run_id,omitempty"`
	Reason      string `json:"reason,omitempty"`
	CreatedAt   string `json:"created_at"`
	UpdatedAt   string `json:"updated_at"`
}
type KnowledgeConflict struct {
	ID               string `json:"id"`
	KnowledgeID      string `json:"knowledge_id"`
	OtherKnowledgeID string `json:"other_knowledge_id"`
	ProjectID        string `json:"project_id,omitempty"`
	KnowledgeDomain  string `json:"knowledge_domain,omitempty"`
	ConflictType     string `json:"conflict_type"`
	DetectedBy       string `json:"detected_by"`
	Status           string `json:"status"`
	Resolution       string `json:"resolution,omitempty"`
	DecisionTicketID string `json:"decision_ticket_id,omitempty"`
	Reason           string `json:"reason,omitempty"`
	ResolvedBy       string `json:"resolved_by,omitempty"`
	ResolvedAt       string `json:"resolved_at,omitempty"`
	CreatedAt        string `json:"created_at"`
}

type DecisionTicket struct {
	ID          string `json:"id"`
	KnowledgeID string `json:"knowledge_id"`
	Kind        string `json:"kind"`
	Reason      string `json:"reason"`
	Status      string `json:"status"`
	CreatedBy   string `json:"created_by,omitempty"`
	CreatedAt   string `json:"created_at"`
	DecidedAt   string `json:"decided_at,omitempty"`
	DecidedBy   string `json:"decided_by,omitempty"`
	Note        string `json:"note,omitempty"`
}
