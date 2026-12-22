package service

import (
	"context"

	"github.com/Jarcem/S.E.A.N/internal/domain"
	"github.com/Jarcem/S.E.A.N/internal/store"
)

// ReconcileWiki ensures every active knowledge item has a corresponding LLM-Wiki
// node, publishing any that are missing. It is idempotent and returns the number
// of nodes published. This is the reconciliation baseline of the periodic
// LLM-Wiki maintenance track; LLM-driven self-update builds on top of it.
func (s *Service) ReconcileWiki(ctx context.Context) (int, error) {
	if s.Wiki == nil {
		return 0, nil
	}
	all, err := s.St.ListAllKnowledge(ctx)
	if err != nil {
		return 0, err
	}
	n := 0
	for _, k := range all {
		if k.Status != "active" {
			continue
		}
		if _, _, err := s.Wiki.Read(k.NodeID); err == nil {
			continue
		}
		if err := s.publishWiki(ctx, k); err != nil {
			return n, err
		}
		n++
	}
	return n, nil
}

// RecordWikiChange enqueues a knowledge change for the Wiki-M maintenance track.
func (s *Service) RecordWikiChange(ctx context.Context, knowledgeID, kind, projectID, domainName string) error {
	e := store.WikiChangeEvent{ID: domain.NewID("wce"), KnowledgeID: knowledgeID, Kind: kind, ProjectID: projectID, KnowledgeDomain: domainName, CreatedAt: domain.Now()}
	return s.St.InsertWikiChangeEvent(ctx, e)
}

// RunWikiMaintenance drains pending wiki change events, rewrites the wiki node for
// each changed active knowledge, then runs the reconciliation baseline for any nodes
// still missing. Deterministic rewrite is the current patch; LLM-authored prose is a
// later layer.
func (s *Service) RunWikiMaintenance(ctx context.Context) (int, error) {
	events, err := s.St.ListPendingWikiChangeEvents(ctx, 200)
	if err != nil {
		return 0, err
	}
	plans, err := s.LoadWikiMaintenancePlans(ctx)
	if err != nil {
		plans = []WikiMaintenancePlanConfig{}
	}
	runID := domain.NewID("wrun")
	_ = s.St.SetSetting(ctx, "wiki_maintenance_last_run_at", domain.Now())
	if len(events) > 0 {
		_ = s.St.SetSetting(ctx, "wiki_maintenance_cursor", events[len(events)-1].ID)
	}
	n := 0
	seen := map[string]bool{}
	for _, e := range events {
		_ = s.St.MarkWikiChangeConsumed(ctx, e.ID, runID)
		if seen[e.KnowledgeID] {
			continue
		}
		seen[e.KnowledgeID] = true
		k, err := s.St.GetKnowledge(ctx, e.KnowledgeID)
		if err != nil || k.Status != "active" {
			continue
		}
		plan := findWikiPlan(plans, k.KnowledgeDomain)
		if s.LLM != nil && plan != nil && plan.LLMEnabled {
			if d, err := s.GenerateWikiDraft(ctx, k.ID, "system"); err == nil {
				if plan.RiskPolicy.AutoPublish {
					if _, err := s.ApplyWikiDraft(ctx, d.ID, "system"); err == nil {
						n++
						continue
					}
				}
				n++ // draft created (not auto-applied)
				continue
			}
		}
		if err := s.writeWiki(ctx, k); err != nil {
			return n, err
		}
		n++
	}
	rn, err := s.ReconcileWiki(ctx)
	if err != nil {
		return n, err
	}
	return n + rn, nil
}

func findWikiPlan(plans []WikiMaintenancePlanConfig, domainName string) *WikiMaintenancePlanConfig {
	for i := range plans {
		if plans[i].KnowledgeDomain == domainName {
			return &plans[i]
		}
	}
	return nil
}
