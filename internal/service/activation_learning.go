package service

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/Jarcem/S.E.A.N/internal/domain"
)

// Defaults from the activation-layer design (§6.2).
const (
	hebbianDelta       = 0.05
	hebbianInitial     = 0.2
	hebbianCap         = 0.9
	hebbianDecayDays   = 30
	hebbianDecayFactor = 0.8
	hebbianTopN        = 3
	activationTraceTTL = 7 * 24 * time.Hour
)

// recordCooccurrences treats a successful search's top results as one
// co-activation observation. It only enqueues pending signals; actual edge
// weight updates run later in RunActivationMaintenance (the asynchronous
// Hebbian batch described in design §6.2).
func (s *Service) recordCooccurrences(ctx context.Context, items []SearchItem) {
	ids := make([]string, 0, hebbianTopN)
	seen := make(map[string]struct{}, hebbianTopN)
	for _, item := range items {
		id := strings.TrimSpace(item.KnowledgeID)
		if id == "" {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		ids = append(ids, id)
		if len(ids) >= hebbianTopN {
			break
		}
	}
	if len(ids) < 2 {
		return
	}
	for i := 0; i < len(ids); i++ {
		for j := i + 1; j < len(ids); j++ {
			_ = s.St.IncrementActivationCooccurrence(ctx, ids[i], ids[j])
		}
	}
}

func hebbianPairKey(src, dst string) string { return src + "\x1f" + dst }

// RunActivationMaintenance consumes pending co-activation signals, applies
// Hebbian increments to implicit_cooccur edges (symmetric, capped at 0.9),
// decays edges unused for 30 days, prunes old traces and refreshes the
// versioned snapshot. It is scheduled periodically by the scheduler.
func (s *Service) RunActivationMaintenance(ctx context.Context) (map[string]int, error) {
	now := time.Now().UTC()
	summary := map[string]int{"learned": 0, "decayed": 0, "traces_pruned": 0, "explicit_links_pruned": 0}
	pending, err := s.St.ListPendingActivationCooccurrences(ctx, 500)
	if err != nil {
		return summary, err
	}
	if len(pending) > 0 {
		edges, err := s.St.ListActivationEdges(ctx)
		if err != nil {
			return summary, err
		}
		weights := map[string]float64{}
		for _, e := range edges {
			if e.EdgeType == "implicit_cooccur" {
				weights[hebbianPairKey(e.SrcID, e.DstID)] = e.Weight
			}
		}
		ts := now.Format(time.RFC3339Nano)
		for _, ev := range pending {
			key := hebbianPairKey(ev.SrcID, ev.DstID)
			w, ok := weights[key]
			if !ok {
				w = hebbianInitial
			}
			nw := w + hebbianDelta*float64(ev.Pending)
			if nw > hebbianCap {
				nw = hebbianCap
			}
			for _, dir := range [][2]string{{ev.SrcID, ev.DstID}, {ev.DstID, ev.SrcID}} {
				if err := s.St.UpsertActivationEdge(ctx, domain.ActivationEdge{SrcID: dir[0], DstID: dir[1], EdgeType: "implicit_cooccur", Weight: nw, Source: "hebbian", UpdatedAt: ts}); err != nil {
					return summary, err
				}
			}
			if err := s.St.ConsumeActivationCooccurrence(ctx, ev.SrcID, ev.DstID, ev.Pending); err != nil {
				return summary, err
			}
			_ = s.audit(ctx, "system", "activation_hebbian", "activation_edge", ev.SrcID+"->"+ev.DstID, "", "allow", fmt.Sprintf("pending=%d weight=%.3f", ev.Pending, nw))
			weights[key] = nw
			summary["learned"]++
		}
	}

	edges, err := s.St.ListActivationEdges(ctx)
	if err != nil {
		return summary, err
	}
	cutoff := now.Add(-time.Duration(hebbianDecayDays) * 24 * time.Hour)
	for _, e := range edges {
		if e.EdgeType != "implicit_cooccur" {
			continue
		}
		seen, perr := time.Parse(time.RFC3339Nano, e.UpdatedAt)
		if perr != nil || seen.After(cutoff) {
			continue
		}
		e.Weight *= hebbianDecayFactor
		e.UpdatedAt = now.Format(time.RFC3339Nano)
		if err := s.St.UpsertActivationEdge(ctx, e); err != nil {
			return summary, err
		}
		_ = s.audit(ctx, "system", "activation_hebbian_decay", "activation_edge", e.SrcID+"->"+e.DstID, "", "allow", fmt.Sprintf("weight=%.4f", e.Weight))
		summary["decayed"]++
	}
	if summary["learned"] > 0 || summary["decayed"] > 0 {
		s.invalidateActivation()
	}

	// SNN-V3: recompute feedback-derived edges from the current feedback
	// state only when the feature is explicitly enabled. RunFeedbackLearning
	// is also callable directly for tests and operator tooling.
	fbCfg, err := s.LoadActivationFeedbackConfig(ctx)
	if err != nil {
		return summary, err
	}
	if fbCfg.Enabled {
		fbSummary, err := s.runFeedbackLearning(ctx, fbCfg, now)
		if err != nil {
			return summary, err
		}
		for k, v := range fbSummary {
			if k == "enabled" {
				continue
			}
			summary[k] += v
		}
		summary["feedback_enabled"] = 1
	} else {
		summary["feedback_enabled"] = 0
	}

	cutoffTrace := now.Add(-activationTraceTTL).Format(time.RFC3339Nano)
	if n, err := s.St.DeleteActivationTracesBefore(ctx, cutoffTrace); err == nil {
		summary["traces_pruned"] = int(n)
	}
	// SNN-V2 legacy repair: explicitly linked edges written before the caps
	// were enforced are pruned across the whole graph so the health check can
	// return to zero violations without manual intervention.
	if n, err := s.PruneLegacyExplicitLinkCaps(ctx); err != nil {
		return summary, err
	} else {
		summary["explicit_links_pruned"] = n
	}
	return summary, nil
}
