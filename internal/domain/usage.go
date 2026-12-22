package domain

// UsageStats holds the raw usage counts for the AUC usage dashboard, computed
// over a fixed window. Rates are derived by the caller so that empty
// denominators stay explicit rather than turning into NaN or a misleading 0.
type UsageStats struct {
	TurnConclusions           int // turn_conclusion rows in the window
	Searches                  int // search_event rows in the window
	SessionsWithTurn          int // distinct non-empty session_id with a turn
	SessionsWithSearchAndTurn int // distinct non-empty session_id with both a search and a turn
	FeedbackSearches          int // distinct search_id with any feedback in the window
	SearchesWithResults       int // distinct search_event id with result_count > 0
}
