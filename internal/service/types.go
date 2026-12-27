package service

import (
	"github.com/Jarcem/S.E.A.N/internal/domain"
)

type SearchOptions struct {
	ProjectID         string `json:"project_id,omitempty"`
	KnowledgeDomain   string `json:"knowledge_domain,omitempty"`
	PostID            string `json:"post_id,omitempty"`
	SessionID         string `json:"session_id,omitempty"`
	HintID            string `json:"hint_id,omitempty"`
	ContractVersion   string `json:"contract_version,omitempty"`
	EntrySource       string `json:"-"`
	APIKeyID          string `json:"-"`
	ExperimentID      string `json:"-"`
	ExperimentArm     string `json:"-"`
	AssignmentSource  string `json:"-"`
	TopK              int    `json:"top_k,omitempty"`
	IncludeEvidence   bool   `json:"include_evidence,omitempty"`
	ActivationEnabled *bool  `json:"activation_enabled,omitempty"`
	TraceEnabled      *bool  `json:"trace_enabled,omitempty"`
}

type SearchItem struct {
	KnowledgeID     string            `json:"knowledge_id"`
	NodeID          string            `json:"node_id"`
	Title           string            `json:"title"`
	Summary         string            `json:"summary"`
	Score           float64           `json:"score"`
	VectorScore     float64           `json:"vector_score,omitempty"`
	BM25Score       float64           `json:"bm25_score,omitempty"`
	ActivationScore float64           `json:"activation_score"`
	ActivationOnly  bool              `json:"activation_only,omitempty"`
	SourceType      string            `json:"source_type"`
	ProjectID       string            `json:"project_id,omitempty"`
	KnowledgeDomain string            `json:"knowledge_domain,omitempty"`
	Confidence      float64           `json:"confidence"`
	LowConfidence   bool              `json:"low_confidence,omitempty"`
	ConflictOpen    bool              `json:"conflict_open,omitempty"`
	ACLPolicyID     string            `json:"acl_policy_id"`
	Status          string            `json:"status"`
	ValidTo         *string           `json:"valid_to,omitempty"`
	Evidence        []domain.Evidence `json:"evidence"`
}

type SearchResponse struct {
	SearchID          string       `json:"search_id,omitempty"`
	Results           []SearchItem `json:"results"`
	Total             int          `json:"total"`
	HasMore           bool         `json:"has_more"`
	ActivationTraceID *string      `json:"activation_trace_id"`
	// ServerElapsedMS is the server-internal retrieval + activation duration
	// observed by SearchKnowledge (milliseconds, microsecond precision). It
	// excludes network/auth/HTTP overhead and is used by the SNN-V offline
	// eval harness for latency P50/P95 when present.
	ServerElapsedMS float64 `json:"server_elapsed_ms,omitempty"`
	// ActivationEnabled is the effective switch for this search; it is recorded
	// in search_event for later adoption analysis and is not returned to agents.
	ActivationEnabled bool `json:"-"`
	// SelfReinforcementGuardApplied reports whether the self-reinforcement guard
	// actually ran for this search (guard enabled; degraded when no session id
	// was supplied).
	SelfReinforcementGuardApplied bool `json:"-"`
	// SelfReinforcementDegraded is true when the guard ran in fail-safe mode
	// because the caller supplied no session id: only active knowledge is
	// returned and provisional/observed knowledge is excluded.
	SelfReinforcementDegraded bool `json:"-"`
	// SelfReinforcement is the agent-visible marker: "off", "applied" or
	// "degraded". HTTP search responses also carry it in the
	// X-SEAN-Self-Reinforcement header.
	SelfReinforcement string `json:"self_reinforcement,omitempty"`
}

type domainView struct {
	Knowledge domain.Knowledge
	Chunk     domain.KnowledgeChunk
}

type domainEvidence = domain.Evidence

func domainAudit(actor, action, resourceType, resourceID, aclID, decision, detail string) domain.AuditEvent {
	return domain.AuditEvent{Actor: actor, ActorType: "api_key", Action: action, ResourceType: resourceType, ResourceID: resourceID, ACLPolicyID: aclID, Decision: decision, Detail: detail}
}
