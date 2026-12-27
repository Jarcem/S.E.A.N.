package domain

// SearchResultRef is one item returned by a search_knowledge call. It is
// persisted in search_event so later feedback can validate the item belongs to
// the search and tell whether activation expansion surfaced it.
type SearchResultRef struct {
	KnowledgeID     string  `json:"knowledge_id"`
	ActivationOnly  bool    `json:"activation_only,omitempty"`
	ActivationScore float64 `json:"activation_score,omitempty"`
}

// SearchEvent records one successful search_knowledge response. It carries a
// search_id that search_feedback refers to.
type SearchEvent struct {
	ID                  string
	SessionID           string
	APIKeyID            string
	ProjectID           string
	KnowledgeDomain     string
	ExperimentID        string
	ExperimentArm       string
	AssignmentSource    string
	HintID              string
	ContractVersion     string
	EntrySource         string
	ActivationEnabled   bool
	ResultCount         int
	ActivationOnlyCount int
	Results             string
	CreatedAt           string
}

// SearchFeedback is one verdict for one returned knowledge item of a search.
// Verdict is adopted|rejected|unused. TaskOutcome is success|partial|failed|unknown.
type SearchFeedback struct {
	ID             string
	SearchID       string
	KnowledgeID    string
	Verdict        string
	TaskOutcome    string
	ActivationOnly bool
	Note           string
	Actor          string
	CreatedAt      string
	UpdatedAt      string
}

// SearchFeedbackAggregate is the raw aggregate computed by the store. Rates
// are derived in the service layer so empty denominators stay explicit.
type SearchFeedbackAggregate struct {
	SearchesTotal          int
	FeedbackSearches       int
	ActivationEligible     int // activation_enabled=1 and result_count>0
	ActivationExposed      int // ActivationEligible with activation_only_count>0
	ReturnedItems          int
	Adopted                int
	Rejected               int
	Unused                 int
	ActivationOnlyItems    int
	ActivationOnlyAdopted  int
	ActivationOnlyRejected int
	ActivationOnlyUnused   int
	TaskOutcomes           map[string]int
}
