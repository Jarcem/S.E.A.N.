package domain

// ExcludedSessionPrefixes are synthetic sessions that must never be counted in
// AUC usage or Wiki-Hint metrics. The match is a case-insensitive prefix:
// "smoke-*", "selftest*" and "eval-*". Empty session ids are not excluded by
// this rule (they are reported separately through *_without_session counts).
var ExcludedSessionPrefixes = []string{"smoke-", "selftest", "eval-"}

// UsageStats holds the raw usage counts for the AUC usage dashboard, computed
// over a fixed window. Rates are derived by the caller so that empty
// denominators stay explicit rather than turning into NaN or a misleading 0.
//
// All counts exclude sessions whose id starts (case-insensitively) with one of
// ExcludedSessionPrefixes, so smoke tests, selftests and eval runs cannot
// inflate or deflate the dashboard. For search_event and turn_conclusion this
// applies at row level; feedback coverage follows the owning search_event.
type UsageStats struct {
	TurnConclusions           int // turn_conclusion rows in the window
	Searches                  int // search_event rows in the window
	SessionsWithTurn          int // distinct non-empty session_id with a turn
	SessionsWithSearchAndTurn int // distinct non-empty session_id with both a search and a turn
	FeedbackSearches          int // distinct search_id with any feedback in the window
	SearchesWithResults       int // distinct search_event id with result_count > 0
	SearchesWithSession       int // searches with a non-empty session_id
	SearchesWithoutSession    int // searches with an empty session_id (degraded)
}

// WikiHintStats holds the raw Wiki-Hint and agent_turn counts for the AUC
// dashboard, computed over the same window as UsageStats. Rates are derived by
// the caller so empty denominators stay null.
//
// Attribution is exact-first: a search_event carrying hint_id links to the
// matching wiki_hint_event (same session when the hint has a session). The
// exact chain is hint_id -> search_event.id -> search_feedback adopted, and is
// used for hint→search and hint→adoption whenever the hint event has at least
// one linked search. Only hint events with no exact link fall back to the
// same-session, 30-minute lookahead approximation. ExactAttributedTurns and
// ApproxFallbackTurns partition HintedTurns so dashboards can state whether the
// rates are exact, mixed or approximate. See wiki_hint_turn_coverage,
// hint_to_search_rate and hint_to_adoption_rate in the design spec (2026-12-23).
type WikiHintStats struct {
	SearchLookaheadMinutes int

	AgentTurns            int // distinct (session_id, turn_id) reported via POST /api/agent/turn
	HintEvents            int // wiki_hint_event rows in the window
	HintedTurns           int // distinct non-empty (session_id, turn_id) with a hint event
	HintExposureCount     int // sum of hint_count across hint events
	HintedTurnsWithSearch int // hinted turns attributed to a search (exact first, fallback otherwise)
	HintAdoptedExposures  int // hint-exposed knowledge_ids adopted via exact chain or same-session fallback
	AdoptedKnowledge      int // distinct knowledge adopted via feedback in the window
	ActiveKnowledge       int // knowledge rows with status='active' (current, not windowed)

	// Attribution observability.
	HintIDLinkedSearches int    // in-window search_event rows with hint_id linked to an existing session-compatible hint event
	ExactAttributedTurns int    // hinted turns with at least one exact hint_id -> search_event link
	ApproxFallbackTurns  int    // hinted turns without any exact link, evaluated by the same-session lookahead fallback
	AttributionMode      string // none | exact | mixed | approximate
}
