package service

import (
	"context"
	"fmt"
	"strings"

	"github.com/Jarcem/SEAN/internal/domain"
)

// authorityRuleMatches reports whether one authority_rules entry matches a
// knowledge item. Supported selectors (all optional, ANDed when present) are
// source_type, source_document_id, knowledge_domain, project_id and owner.
// Rules that only use legacy selectors keep working unchanged.
func authorityRuleMatches(rule map[string]any, k domain.Knowledge) bool {
	if rule == nil {
		return false
	}
	checks := []struct {
		key   string
		value string
	}{
		{"source_type", k.SourceType},
		{"source_document_id", k.SourceDocumentID},
		{"knowledge_domain", k.KnowledgeDomain},
		{"project_id", k.ProjectID},
		{"owner", k.Owner},
	}
	for _, c := range checks {
		raw, ok := rule[c.key]
		if !ok {
			continue
		}
		if fmt.Sprint(raw) != c.value {
			return false
		}
	}
	return true
}

// evaluateAuthority evaluates the configured authority_rules against k and
// returns (level, reason). The first matching rule wins (preserving the legacy
// behavior of the original source_type/domain/project-only matcher). No rule
// match yields (0, "").
func (s *Service) evaluateAuthority(ctx context.Context, k domain.Knowledge) (int, string) {
	gcfg, err := s.LoadGovernanceConfig(ctx)
	if err != nil {
		gcfg = DefaultGovernanceConfig()
	}
	for i, rule := range gcfg.AuthorityRules {
		if !authorityRuleMatches(rule, k) {
			continue
		}
		rawLevel, hasLevel := rule["level"]
		if !hasLevel {
			continue
		}
		level := 0
		switch lv := rawLevel.(type) {
		case float64:
			level = int(lv)
		case int:
			level = lv
		case int64:
			level = int(lv)
		case string:
			_, _ = fmt.Sscanf(lv, "%d", &level)
		}
		reason := ""
		if raw, ok := rule["reason"]; ok && raw != nil {
			reason = strings.TrimSpace(fmt.Sprint(raw))
		}
		if reason == "" {
			if raw, ok := rule["id"]; ok && raw != nil {
				reason = "rule:" + strings.TrimSpace(fmt.Sprint(raw))
			} else {
				reason = fmt.Sprintf("authority_rule[%d]", i)
			}
		}
		return level, reason
	}
	return 0, ""
}

// authorityLevel returns a knowledge item's R-03 authority level (0 = unknown):
// the persisted value when one has been stored, otherwise the evaluated
// authority_rules result (legacy rows that predate persistence).
func (s *Service) authorityLevel(ctx context.Context, k domain.Knowledge) int {
	level, _ := s.effectiveAuthority(ctx, k)
	return level
}

// effectiveAuthority returns the persisted authority when one has been stored,
// falling back to evaluating rules for legacy rows that predate persistence.
func (s *Service) effectiveAuthority(ctx context.Context, k domain.Knowledge) (int, string) {
	if k.AuthorityLevel != 0 || strings.TrimSpace(k.AuthorityReason) != "" {
		return k.AuthorityLevel, k.AuthorityReason
	}
	return s.evaluateAuthority(ctx, k)
}

// refreshAuthority recomputes authority on a knowledge item before a manual
// edit or rollback. A matching rule updates the persisted level/reason; when no
// rule matches, previously rule-derived authority is cleared so it cannot go
// stale, while an explicit manual authority reason is preserved for traceability.
func (s *Service) refreshAuthority(ctx context.Context, k *domain.Knowledge) {
	if k == nil {
		return
	}
	level, reason := s.evaluateAuthority(ctx, *k)
	if level != 0 || reason != "" {
		k.AuthorityLevel, k.AuthorityReason = level, reason
		return
	}
	if k.AuthorityReason == "" || strings.HasPrefix(k.AuthorityReason, "rule:") || strings.HasPrefix(k.AuthorityReason, "authority_rule[") {
		k.AuthorityLevel = 0
		k.AuthorityReason = ""
	}
}
