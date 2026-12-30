package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/Jarcem/SEAN/internal/domain"
	"github.com/Jarcem/SEAN/internal/store"
)

// ReconcileWiki ensures every active knowledge item has a corresponding LLM-Wiki
// node, publishing any that are missing. It is idempotent and returns the number
// of nodes published. This is the reconciliation baseline of the periodic
// LLM-Wiki maintenance track; LLM-driven self-update builds on top of it.
func (s *Service) ReconcileWiki(ctx context.Context) (int, error) {
	return s.reconcileWikiExcept(ctx, nil)
}

// reconcileWikiExcept is the reconciliation baseline with an optional skip set.
// RunWikiMaintenance uses it so a held/unpublished Create or other pending
// patch draft is not bypassed by the baseline publishing the missing node.
func (s *Service) reconcileWikiExcept(ctx context.Context, skip map[string]bool) (int, error) {
	if s.Wiki == nil {
		return 0, nil
	}
	all, err := s.St.ListAllKnowledge(ctx)
	if err != nil {
		return 0, err
	}
	plans, _ := s.LoadWikiMaintenancePlans(ctx)
	n := 0
	for _, k := range all {
		if k.Status != "active" {
			continue
		}
		// A saved plan with enabled=false disables automated Wiki maintenance
		// for its domain, including the reconciliation baseline.
		if p := findWikiPlan(plans, k.KnowledgeDomain); p != nil && !p.Enabled {
			continue
		}
		if skip != nil && skip[k.ID] {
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

// wikiMaintenanceEligibleStatus reports which knowledge lifecycle states the
// maintenance loop processes. Unreviewed/inactive states are skipped so a
// patch can never mutate an unapproved item; expired/merged/superseded items
// still need Expire/Merge patches.
func wikiMaintenanceEligibleStatus(status string) bool {
	switch status {
	case "active", "expired", "merged", "superseded":
		return true
	}
	return false
}

// RunWikiMaintenance drains pending wiki change events and turns each changed
// knowledge item into a typed Wiki-M patch draft:
//
//	expired -> Expire; missing node -> Create; open conflict -> Conflict;
//	merged/duplicate -> Merge; rejected feedback -> Correct;
//	explicit links -> Link; otherwise -> Update.
//
// When an LLM is available and enabled by the domain plan the strict patch
// contract is used; otherwise deterministic fallbacks are generated and held
// for human review. A draft that passed the evidence/risk gates is auto-applied
// when the plan risk policy allows automatic publishing; held drafts and
// drafts under auto_publish=false stay in the draft area for review. The
// reconciliation baseline still publishes active nodes that are missing.
func (s *Service) RunWikiMaintenance(ctx context.Context) (int, error) {
	events, err := s.St.ListPendingWikiChangeEvents(ctx, 200)
	if err != nil {
		return 0, err
	}
	plans, err := s.LoadWikiMaintenancePlans(ctx)
	if err != nil {
		plans = []WikiMaintenancePlanConfig{}
	}
	now := time.Now().UTC()
	lastRuns := s.loadWikiPlanLastRuns(ctx)
	touchedDomains := map[string]bool{}
	cursorID := ""
	runID := domain.NewID("wrun")
	_ = s.St.SetSetting(ctx, "wiki_maintenance_last_run_at", domain.Now())
	_ = s.audit(ctx, "system", "wiki_run_start", "wiki_run", runID, "", "allow", fmt.Sprintf("events=%d", len(events)))
	n := 0
	tokens := 0
	seen := map[string]bool{}
	skipReconcileSet := map[string]bool{}
	var firstErr error
	for _, e := range events {
		k, gerr := s.St.GetKnowledge(ctx, e.KnowledgeID)
		if gerr != nil {
			if errors.Is(gerr, store.ErrNotFound) {
				// Source knowledge no longer exists: drain the stale event.
				_ = s.St.MarkWikiChangeConsumed(ctx, e.ID, runID)
				cursorID = e.ID
				continue
			}
			if firstErr == nil {
				firstErr = gerr
			}
			continue
		}
		if seen[k.ID] {
			_ = s.St.MarkWikiChangeConsumed(ctx, e.ID, runID)
			cursorID = e.ID
			touchedDomains[k.KnowledgeDomain] = true
			continue
		}
		plan := s.defaultWikiPlanForDomain(k.KnowledgeDomain)
		if p := findWikiPlan(plans, k.KnowledgeDomain); p != nil {
			plan = *p
		}
		// Dynamic plan controls (R-05/Wiki-M config): disabled domains and
		// events still inside the merge window stay pending; a domain whose
		// per-plan interval has not elapsed also waits for a later run.
		if !plan.Enabled {
			continue
		}
		if !wikiPlanEventReady(e.CreatedAt, plan.MergeWindowSeconds, now) {
			continue
		}
		if !wikiPlanIntervalDue(lastRuns, k.KnowledgeDomain, plan.IntervalMinutes, now) {
			continue
		}
		seen[k.ID] = true
		if !wikiMaintenanceEligibleStatus(k.Status) {
			_ = s.St.MarkWikiChangeConsumed(ctx, e.ID, runID)
			cursorID = e.ID
			touchedDomains[k.KnowledgeDomain] = true
			continue
		}
		d, usage, gerr := s.generateWikiPatch(ctx, k.ID, "", "system", runID)
		tokens += usage.TotalTokens
		if gerr != nil {
			if errors.Is(gerr, ErrWikiPatchNoChange) {
				// Deterministic rewrite equals the current page: no-op, drain.
				_ = s.St.MarkWikiChangeConsumed(ctx, e.ID, runID)
				cursorID = e.ID
				touchedDomains[k.KnowledgeDomain] = true
				continue
			}
			// Leave the event pending so a later run can retry; do not advance
			// the cursor past a source that failed to generate.
			_ = s.audit(ctx, "system", "wiki_patch_error", "wiki_change_event", e.ID, k.ACLPolicyID, "deny", gerr.Error())
			if firstErr == nil {
				firstErr = gerr
			}
			continue
		}
		_ = s.St.MarkWikiChangeConsumed(ctx, e.ID, runID)
		cursorID = e.ID
		touchedDomains[k.KnowledgeDomain] = true
		n++
		if d.Status != "published" {
			// Leave the page for review: the reconciliation baseline must not
			// create/publish a node whose patch is held or waiting for manual
			// apply.
			if _, exists := s.wikiCurrentContent(nodeOf(k)); !exists {
				skipReconcileSet[k.ID] = true
			}
		}
		if d.Status == "draft" && plan.RiskPolicy.AutoPublish {
			if _, aerr := s.ApplyWikiDraft(ctx, d.ID, "system"); aerr != nil {
				_ = s.audit(ctx, "system", "wiki_patch_apply_error", "wiki_draft", d.ID, k.ACLPolicyID, "deny", aerr.Error())
			}
		}
	}
	for d := range touchedDomains {
		lastRuns[d] = now.Format(time.RFC3339Nano)
	}
	if len(touchedDomains) > 0 {
		if raw, jerr := json.Marshal(lastRuns); jerr == nil {
			_ = s.St.SetSetting(ctx, wikiPlanLastRunSetting, string(raw))
		}
	}
	if cursorID != "" {
		_ = s.St.SetSetting(ctx, "wiki_maintenance_cursor", cursorID)
	}
	if tokens > 0 {
		_ = s.St.SetSetting(ctx, "wiki_maintenance_last_llm_tokens", fmt.Sprint(tokens))
	}
	// Held or pending patches are human-review gates: the reconciliation
	// baseline must not create/publish their missing node behind the reviewer's
	// back, including across repeated maintenance runs with no new events.
	for _, status := range []string{"draft", "hold", "approved"} {
		if drafts, derr := s.St.ListWikiDrafts(ctx, status, 200); derr == nil {
			for _, d := range drafts {
				skipReconcileSet[d.KnowledgeID] = true
			}
		}
	}
	rn, rerr := s.reconcileWikiExcept(ctx, skipReconcileSet)
	if rerr != nil {
		_ = s.audit(ctx, "system", "wiki_run_failed", "wiki_run", runID, "", "deny", rerr.Error())
		return n + rn, rerr
	}
	detail := fmt.Sprintf("events=%d patches=%d reconciled=%d llm_tokens=%d", len(events), n, rn, tokens)
	if firstErr != nil {
		_ = s.audit(ctx, "system", "wiki_run_partial", "wiki_run", runID, "", "deny", detail+"; first_error="+firstErr.Error())
		return n + rn, firstErr
	}
	_ = s.audit(ctx, "system", "wiki_run_done", "wiki_run", runID, "", "allow", detail)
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

const wikiPlanLastRunSetting = "wiki_maintenance_plan_last_run"

// loadWikiPlanLastRuns returns the per-domain last successful maintenance run
// timestamps. It carries the dynamic interval_minutes state across runs; a
// missing/invalid entry is treated as "due now".
func (s *Service) loadWikiPlanLastRuns(ctx context.Context) map[string]string {
	out := map[string]string{}
	raw, ok, err := s.St.GetSetting(ctx, wikiPlanLastRunSetting)
	if err == nil && ok && raw != "" {
		_ = json.Unmarshal([]byte(raw), &out)
	}
	if out == nil {
		out = map[string]string{}
	}
	return out
}

// wikiPlanIntervalDue reports whether a domain is due for maintenance under
// its configured interval_minutes. Intervals are evaluated against the last
// successful run recorded by RunWikiMaintenance; no prior run means due now.
func wikiPlanIntervalDue(lastRuns map[string]string, domain string, intervalMinutes int, now time.Time) bool {
	if intervalMinutes <= 0 {
		return true
	}
	raw := lastRuns[domain]
	if raw == "" {
		return true
	}
	t, err := time.Parse(time.RFC3339Nano, raw)
	if err != nil {
		return true
	}
	return !now.Before(t.Add(time.Duration(intervalMinutes) * time.Minute))
}

// wikiPlanEventReady reports whether an event has passed the plan's merge
// window. Events younger than merge_window_seconds stay pending so a burst of
// edits can be coalesced by a later run.
func wikiPlanEventReady(createdAt string, mergeWindowSeconds int, now time.Time) bool {
	if mergeWindowSeconds <= 0 {
		return true
	}
	t, err := time.Parse(time.RFC3339Nano, createdAt)
	if err != nil {
		return true
	}
	return !now.Before(t.Add(time.Duration(mergeWindowSeconds) * time.Second))
}
