package service

import "github.com/Jarcem/S.E.A.N/internal/domain"

func domainSearchEventForMetrics() domain.SearchEvent {
	return domain.SearchEvent{
		ID:                "srch-metrics-1",
		SessionID:         "sess-metrics",
		APIKeyID:          "",
		ActivationEnabled: true,
		ResultCount:       2,
		Results:           `[{"knowledge_id":"k1"},{"knowledge_id":"k2","activation_only":true}]`,
		CreatedAt:         domain.Now(),
	}
}
