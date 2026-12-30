package domain

// ErrorCitationReview is one human review verdict for an adopted search
// feedback item. It is keyed by (search_id, knowledge_id, reviewer) so
// multiple reviewers may independently review the same item and a reviewer can
// correct their own earlier verdict.
//
// ActivationOnly and Arm are derived server-side at submission time and are
// never accepted from a client: ActivationOnly mirrors the reviewed
// search_feedback row and Arm mirrors search_event.activation_enabled
// ("on" when activation was enabled, "off" otherwise).
type ErrorCitationReview struct {
	ID             string `json:"id"`
	SearchID       string `json:"search_id"`
	KnowledgeID    string `json:"knowledge_id"`
	ActivationOnly bool   `json:"activation_only"`
	Arm            string `json:"arm"`
	Reviewer       string `json:"reviewer"`
	Verdict        string `json:"verdict"`
	Note           string `json:"note"`
	ReviewedAt     string `json:"reviewed_at"`
	CreatedAt      string `json:"created_at"`
	UpdatedAt      string `json:"updated_at"`
}

// ErrorCitationAggregate is the raw monitor aggregate over reviewed adopted
// search feedback items. ReviewedAdoptedItems counts distinct adopted
// (search_id, knowledge_id) pairs that have at least one review; Errors counts
// those pairs for which at least one review verdict is not "correct" (so
// conflicting reviewers make the item count as an error).
type ErrorCitationAggregate struct {
	ReviewedAdoptedItems int
	Errors               int
}
