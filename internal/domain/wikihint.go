package domain

// WikiHintItem is one non-citable Wiki summary hint surfaced to an agent before
// it starts answering. It deliberately carries no body, evidence, or wiki page
// content: only enough for the model to know the knowledge base contains this
// item and to decide whether to call search_knowledge for details.
type WikiHintItem struct {
	KnowledgeID     string  `json:"knowledge_id"`
	Title           string  `json:"title"`
	SummaryShort    string  `json:"summary_short"`
	ProjectID       string  `json:"project_id"`
	KnowledgeDomain string  `json:"knowledge_domain"`
	Confidence      float64 `json:"confidence"`
	UpdatedAt       string  `json:"updated_at"`
}

// WikiHintEvent records one wiki-hint exposure. It is deliberately separate from
// search_event: a hint is not a retrieval and must not inflate search_task_coverage.
type WikiHintEvent struct {
	ID        string
	SessionID string
	TurnID    string
	Platform  string
	Query     string
	Hints     string
	HintCount int
	CreatedAt string
}

// AgentTurn records one platform turn reported through POST /api/agent/turn.
// It is the denominator for wiki_hint_turn_coverage and carries no message
// content: only identifiers plus optional platform/scope metadata.
type AgentTurn struct {
	ID              string
	SessionID       string
	TurnID          string
	Platform        string
	ProjectID       string
	KnowledgeDomain string
	CreatedAt       string
}

// WikiSummaryCard is the derived read model for one LLM-Wiki summary (the same
// title + summary that writeWiki publishes as a node).
type WikiSummaryCard struct {
	KnowledgeID     string  `json:"knowledge_id"`
	Title           string  `json:"title"`
	Summary         string  `json:"summary"`
	ProjectID       string  `json:"project_id"`
	KnowledgeDomain string  `json:"knowledge_domain"`
	Confidence      float64 `json:"confidence"`
	Status          string  `json:"status"`
	UpdatedAt       string  `json:"updated_at"`
	Active          bool    `json:"active"`
}
