package service

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/Jarcem/S.E.A.N/internal/domain"
)

// Settings key for the SNN-V3 feedback→Hebbian learning configuration.
const activationFeedbackConfigSetting = "activation_feedback_config"

// Audit action names for feedback learning (SNN-V detail §5.4).
const (
	auditActivationFeedbackLearned         = "activation_feedback_learned"
	auditActivationFeedbackRejectedPenalty = "activation_feedback_rejected_penalty"
	auditActivationFeedbackEdgeRemoved     = "activation_feedback_edge_removed"
	auditActivationFeedbackIgnored         = "activation_feedback_ignored"
)

// ActivationFeedbackConfig is the persisted global configuration of the
// SNN-V3 feedback→Hebbian recomputation. Defaults follow SNN-V detail §5.2:
// feature disabled by default; G1/G4 operators enable it explicitly.
type ActivationFeedbackConfig struct {
	Enabled             bool    `json:"enabled"`
	WindowDays          int     `json:"window_days"`
	InitialWeight       float64 `json:"initial_weight"`
	Cap                 float64 `json:"cap"`
	DeltaPos            float64 `json:"delta_pos"`
	NegCoeff            float64 `json:"neg_coeff"`
	DeltaNeg            float64 `json:"delta_neg"`
	MinAdoptedPerSearch int     `json:"min_adopted_per_search"`
	MaxAdoptedPerSearch int     `json:"max_adopted_per_search"`
	SessionDedupeDays   int     `json:"session_dedupe_days"`
}

// DefaultActivationFeedbackConfig returns the locked SNN-V3 initial values.
func DefaultActivationFeedbackConfig() ActivationFeedbackConfig {
	return ActivationFeedbackConfig{
		Enabled:             false,
		WindowDays:          30,
		InitialWeight:       0.2,
		Cap:                 0.9,
		DeltaPos:            0.1,
		NegCoeff:            0.5,
		DeltaNeg:            0.05,
		MinAdoptedPerSearch: 2,
		MaxAdoptedPerSearch: 10,
		SessionDedupeDays:   30,
	}
}

func validateFeedbackUnit(name string, v float64, allowZero bool) error {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return fmt.Errorf("%s must be a finite number", name)
	}
	if allowZero {
		if v < 0 || v > 1 {
			return fmt.Errorf("%s must be in [0,1], got %v", name, v)
		}
		return nil
	}
	if v <= 0 || v > 1 {
		return fmt.Errorf("%s must be in (0,1], got %v", name, v)
	}
	return nil
}

// Validate checks every SNN-V3 feedback learning parameter. DeltaNeg is the
// derived per-negative-search weight reduction (delta_pos × neg_coeff with
// the locked defaults); it is range-checked here and exposed for operators,
// while the weight formula deterministically uses neg_coeff as specified in
// SNN-V detail §5.2.
func (c ActivationFeedbackConfig) Validate() error {
	if c.WindowDays < 1 || c.WindowDays > 365 {
		return fmt.Errorf("window_days must be in [1,365], got %d", c.WindowDays)
	}
	if err := validateFeedbackUnit("initial_weight", c.InitialWeight, false); err != nil {
		return err
	}
	if err := validateFeedbackUnit("cap", c.Cap, false); err != nil {
		return err
	}
	if c.InitialWeight > c.Cap {
		return fmt.Errorf("initial_weight (%v) must not exceed cap (%v)", c.InitialWeight, c.Cap)
	}
	if err := validateFeedbackUnit("delta_pos", c.DeltaPos, false); err != nil {
		return err
	}
	if err := validateFeedbackUnit("neg_coeff", c.NegCoeff, true); err != nil {
		return err
	}
	if err := validateFeedbackUnit("delta_neg", c.DeltaNeg, true); err != nil {
		return err
	}
	if c.MinAdoptedPerSearch < 2 || c.MinAdoptedPerSearch > 100 {
		return fmt.Errorf("min_adopted_per_search must be in [2,100], got %d", c.MinAdoptedPerSearch)
	}
	if c.MaxAdoptedPerSearch < 2 || c.MaxAdoptedPerSearch > 100 {
		return fmt.Errorf("max_adopted_per_search must be in [2,100], got %d", c.MaxAdoptedPerSearch)
	}
	if c.MaxAdoptedPerSearch < c.MinAdoptedPerSearch {
		return fmt.Errorf("max_adopted_per_search (%d) must be >= min_adopted_per_search (%d)", c.MaxAdoptedPerSearch, c.MinAdoptedPerSearch)
	}
	if c.SessionDedupeDays < 1 || c.SessionDedupeDays > 365 {
		return fmt.Errorf("session_dedupe_days must be in [1,365], got %d", c.SessionDedupeDays)
	}
	return nil
}

// LoadActivationFeedbackConfig reads the persisted config, falling back to the
// documented defaults when no row exists. Missing JSON fields keep defaults.
func (s *Service) LoadActivationFeedbackConfig(ctx context.Context) (ActivationFeedbackConfig, error) {
	cfg := DefaultActivationFeedbackConfig()
	raw, ok, err := s.St.GetSetting(ctx, activationFeedbackConfigSetting)
	if err != nil {
		return cfg, err
	}
	if ok && strings.TrimSpace(raw) != "" {
		if err := json.Unmarshal([]byte(raw), &cfg); err != nil {
			return cfg, fmt.Errorf("parse %s: %w", activationFeedbackConfigSetting, err)
		}
	}
	return cfg, nil
}

// SaveActivationFeedbackConfig validates, persists and audits the config.
func (s *Service) SaveActivationFeedbackConfig(ctx context.Context, cfg ActivationFeedbackConfig, actor string) (ActivationFeedbackConfig, error) {
	if err := cfg.Validate(); err != nil {
		return cfg, err
	}
	raw, err := json.Marshal(cfg)
	if err != nil {
		return cfg, err
	}
	if err := s.St.SetSetting(ctx, activationFeedbackConfigSetting, string(raw)); err != nil {
		return cfg, err
	}
	_ = s.audit(ctx, actor, "config_change", "activation_feedback_config", "default", "", "allow",
		fmt.Sprintf("enabled=%t window_days=%d initial_weight=%v cap=%v delta_pos=%v neg_coeff=%v delta_neg=%v min_adopted=%d max_adopted=%d session_dedupe_days=%d",
			cfg.Enabled, cfg.WindowDays, cfg.InitialWeight, cfg.Cap, cfg.DeltaPos, cfg.NegCoeff, cfg.DeltaNeg, cfg.MinAdoptedPerSearch, cfg.MaxAdoptedPerSearch, cfg.SessionDedupeDays))
	return cfg, nil
}

// feedbackPair is an unordered knowledge pair with A < B.
type feedbackPair struct{ A, B string }

func newFeedbackPair(x, y string) feedbackPair {
	if x <= y {
		return feedbackPair{A: x, B: y}
	}
	return feedbackPair{A: y, B: x}
}

func (p feedbackPair) key() string { return p.A + "<->" + p.B }

func feedbackOutcomeWeight(outcome string) float64 {
	switch strings.ToLower(strings.TrimSpace(outcome)) {
	case TaskOutcomeSuccess:
		return 1.0
	case TaskOutcomePartial:
		return 0.5
	default:
		return 0
	}
}

type feedbackSearchGroup struct {
	SearchID    string
	SessionID   string
	TaskOutcome string
	CreatedAt   time.Time
	Adopted     []string
	Rejected    []string
}

type feedbackPairEvidence struct {
	Cpos  float64
	Cneg  int
	Count int // distinct positive searches that contributed to Cpos
}

func roundFeedbackWeight(w float64) float64 {
	return math.Round(w*1e6) / 1e6
}

func containsStringValue(xs []string, v string) bool {
	for _, x := range xs {
		if x == v {
			return true
		}
	}
	return false
}

// RunFeedbackLearning recomputes feedback_cooccur edges from the current
// search_feedback state within the configured window. It is idempotent: the
// same feedback state always produces the same edge set, and unchanged edges
// are neither re-written nor re-audited. When the feature is disabled it is a
// no-op returning {"enabled":0}.
func (s *Service) RunFeedbackLearning(ctx context.Context) (map[string]int, error) {
	cfg, err := s.LoadActivationFeedbackConfig(ctx)
	if err != nil {
		return map[string]int{"enabled": 0}, err
	}
	if !cfg.Enabled {
		return map[string]int{"enabled": 0}, nil
	}
	return s.runFeedbackLearning(ctx, cfg, time.Now().UTC())
}

func (s *Service) runFeedbackLearning(ctx context.Context, cfg ActivationFeedbackConfig, now time.Time) (map[string]int, error) {
	summary := map[string]int{
		"enabled":  1,
		"searches": 0, "pairs": 0,
		"learned": 0, "created": 0, "updated": 0, "unchanged": 0,
		"removed": 0, "ignored": 0, "penalized": 0,
		"feedback_learned": 0, "feedback_created": 0, "feedback_updated": 0,
		"feedback_unchanged": 0, "feedback_removed": 0, "feedback_ignored": 0,
		"feedback_penalized": 0,
	}
	since := now.Add(-time.Duration(cfg.WindowDays) * 24 * time.Hour).Format(time.RFC3339Nano)
	signals, err := s.St.ListActivationFeedbackSignals(ctx, since)
	if err != nil {
		return summary, err
	}

	// Group rows by search. A search has one task_outcome and one session in
	// normal operation (SubmitSearchFeedback writes them uniformly); the first
	// row wins if legacy data disagrees.
	groups := map[string]*feedbackSearchGroup{}
	order := make([]string, 0)
	for _, sig := range signals {
		created, perr := time.Parse(time.RFC3339Nano, sig.CreatedAt)
		if perr != nil {
			created, perr = time.Parse(time.RFC3339, sig.CreatedAt)
		}
		if perr != nil {
			continue
		}
		g, ok := groups[sig.SearchID]
		if !ok {
			g = &feedbackSearchGroup{SearchID: sig.SearchID, SessionID: strings.TrimSpace(sig.SessionID), TaskOutcome: strings.ToLower(strings.TrimSpace(sig.TaskOutcome)), CreatedAt: created}
			groups[sig.SearchID] = g
			order = append(order, sig.SearchID)
		}
		kid := strings.TrimSpace(sig.KnowledgeID)
		if kid == "" {
			continue
		}
		switch strings.ToLower(strings.TrimSpace(sig.Verdict)) {
		case SearchVerdictAdopted:
			if !containsStringValue(g.Adopted, kid) {
				g.Adopted = append(g.Adopted, kid)
			}
		case SearchVerdictRejected:
			if !containsStringValue(g.Rejected, kid) {
				g.Rejected = append(g.Rejected, kid)
			}
		}
	}
	searches := make([]*feedbackSearchGroup, 0, len(order))
	for _, id := range order {
		if g := groups[id]; g != nil {
			sort.Strings(g.Adopted)
			sort.Strings(g.Rejected)
			searches = append(searches, g)
		}
	}
	sort.Slice(searches, func(i, j int) bool {
		if !searches[i].CreatedAt.Equal(searches[j].CreatedAt) {
			return searches[i].CreatedAt.Before(searches[j].CreatedAt)
		}
		return searches[i].SearchID < searches[j].SearchID
	})
	summary["searches"] = len(searches)

	posPairs := map[feedbackPair]float64{}
	negPairs := map[feedbackPair]int{}
	posSearchIDs := map[feedbackPair]map[string]struct{}{}
	lastCounted := map[string]time.Time{}
	dedupeWindow := time.Duration(cfg.SessionDedupeDays) * 24 * time.Hour

	for _, g := range searches {
		if len(g.Adopted) == 0 {
			continue
		}
		// Too many adopted items in one search is noisy: ignore the whole
		// search for both positive and negative evidence, and audit it.
		if len(g.Adopted) > cfg.MaxAdoptedPerSearch {
			summary["ignored"]++
			summary["feedback_ignored"]++
			_ = s.audit(ctx, "system", auditActivationFeedbackIgnored, "search", g.SearchID, "", "allow",
				fmt.Sprintf("reason=adopted_exceeds_max adopted=%d max=%d session_id=%s", len(g.Adopted), cfg.MaxAdoptedPerSearch, g.SessionID))
			continue
		}
		// R-11: feedback without a session never participates in learning.
		if g.SessionID == "" {
			continue
		}
		// Negative evidence: one adopted and one rejected in the same search
		// contributes once to C_neg for pair (r,a), independent of outcome.
		for _, r := range g.Rejected {
			for _, a := range g.Adopted {
				if r == a {
					continue
				}
				negPairs[newFeedbackPair(r, a)]++
			}
		}
		if len(g.Adopted) < cfg.MinAdoptedPerSearch {
			continue
		}
		weight := feedbackOutcomeWeight(g.TaskOutcome)
		if weight <= 0 {
			// failed/unknown produce no positive learning.
			continue
		}
		for i := 0; i < len(g.Adopted); i++ {
			for j := i + 1; j < len(g.Adopted); j++ {
				p := newFeedbackPair(g.Adopted[i], g.Adopted[j])
				// Session+pair dedupe: one count per session/pair within
				// session_dedupe_days.
				dk := g.SessionID + "\x1f" + p.key()
				if last, ok := lastCounted[dk]; ok {
					delta := g.CreatedAt.Sub(last)
					if delta >= 0 && delta < dedupeWindow {
						continue
					}
				}
				posPairs[p] += weight
				lastCounted[dk] = g.CreatedAt
				if posSearchIDs[p] == nil {
					posSearchIDs[p] = map[string]struct{}{}
				}
				posSearchIDs[p][g.SearchID] = struct{}{}
			}
		}
	}

	// Compute desired weights from C_eff. Negative evidence lowers C_eff and
	// therefore weight but never creates a negative edge or affects explicit
	// links (SNN-V detail §5.2 / D4).
	desired := map[feedbackPair]feedbackPairEvidence{}
	for p, cpos := range posPairs {
		if cpos <= 0 {
			continue
		}
		cneg := negPairs[p]
		desired[p] = feedbackPairEvidence{Cpos: cpos, Cneg: cneg, Count: len(posSearchIDs[p])}
	}
	// Store weights separately to keep evidence formatting explicit.
	weights := make(map[feedbackPair]float64, len(desired))
	for p, ev := range desired {
		ceff := ev.Cpos - cfg.NegCoeff*float64(ev.Cneg)
		if ceff < 0 {
			ceff = 0
		}
		w := cfg.InitialWeight + cfg.DeltaPos*ceff
		if w > cfg.Cap {
			w = cfg.Cap
		}
		weights[p] = roundFeedbackWeight(w)
	}
	summary["pairs"] = len(weights)

	existingEdges, err := s.St.ListActivationEdgesByType(ctx, "feedback_cooccur")
	if err != nil {
		return summary, err
	}
	type directedPair struct{ Src, Dst string }
	existing := map[directedPair]domain.ActivationEdge{}
	for _, e := range existingEdges {
		existing[directedPair{Src: e.SrcID, Dst: e.DstID}] = e
	}

	ts := now.Format(time.RFC3339Nano)
	changedAny := false
	directions := func(a, b string) [2][2]string {
		return [2][2]string{{a, b}, {b, a}}
	}
	sortedDesired := make([]feedbackPair, 0, len(desired))
	for p := range desired {
		sortedDesired = append(sortedDesired, p)
	}
	sort.Slice(sortedDesired, func(i, j int) bool {
		if sortedDesired[i].A != sortedDesired[j].A {
			return sortedDesired[i].A < sortedDesired[j].A
		}
		return sortedDesired[i].B < sortedDesired[j].B
	})
	for _, p := range sortedDesired {
		ev := desired[p]
		w := weights[p]
		dirs := directions(p.A, p.B)
		unchanged := true
		existed := false
		for _, dir := range dirs {
			if e, ok := existing[directedPair{Src: dir[0], Dst: dir[1]}]; ok {
				existed = true
				if e.Source != "feedback" || math.Abs(e.Weight-w) > 1e-9 {
					unchanged = false
				}
			} else {
				unchanged = false
			}
		}
		if ev.Cneg > 0 {
			summary["penalized"]++
			summary["feedback_penalized"]++
		}
		if unchanged {
			summary["unchanged"]++
			summary["feedback_unchanged"]++
			continue
		}
		for _, dir := range dirs {
			if err := s.St.UpsertActivationEdge(ctx, domain.ActivationEdge{SrcID: dir[0], DstID: dir[1], EdgeType: "feedback_cooccur", Weight: w, Source: "feedback", UpdatedAt: ts}); err != nil {
				return summary, err
			}
		}
		changedAny = true
		summary["learned"]++
		summary["feedback_learned"]++
		if existed {
			summary["updated"]++
			summary["feedback_updated"]++
		} else {
			summary["created"]++
			summary["feedback_created"]++
		}
		_ = s.audit(ctx, "system", auditActivationFeedbackLearned, "activation_edge", p.A+"<->"+p.B, "", "allow",
			fmt.Sprintf("pair=%s<->%s c_pos=%.3f c_neg=%d weight=%.6f searches=%d", p.A, p.B, ev.Cpos, ev.Cneg, w, ev.Count))
		if ev.Cneg > 0 {
			_ = s.audit(ctx, "system", auditActivationFeedbackRejectedPenalty, "activation_edge", p.A+"<->"+p.B, "", "allow",
				fmt.Sprintf("pair=%s<->%s c_pos=%.3f c_neg=%d neg_coeff=%.3f delta_neg=%.3f weight=%.6f", p.A, p.B, ev.Cpos, ev.Cneg, cfg.NegCoeff, cfg.DeltaNeg, w))
		}
	}

	// Delete feedback_cooccur edges whose pair no longer has positive
	// evidence (e.g. feedback was replaced, changed, expired out of the
	// window, or a stale edge remains from an earlier run).
	removedPairs := map[feedbackPair]domain.ActivationEdge{}
	for dp, e := range existing {
		p := newFeedbackPair(dp.Src, dp.Dst)
		if _, ok := weights[p]; !ok {
			if _, seen := removedPairs[p]; !seen || e.Weight > removedPairs[p].Weight {
				removedPairs[p] = e
			}
		}
	}
	sortedRemoved := make([]feedbackPair, 0, len(removedPairs))
	for p := range removedPairs {
		sortedRemoved = append(sortedRemoved, p)
	}
	sort.Slice(sortedRemoved, func(i, j int) bool {
		if sortedRemoved[i].A != sortedRemoved[j].A {
			return sortedRemoved[i].A < sortedRemoved[j].A
		}
		return sortedRemoved[i].B < sortedRemoved[j].B
	})
	for _, p := range sortedRemoved {
		prev := removedPairs[p]
		deletedAny := false
		for _, dir := range directions(p.A, p.B) {
			ok, derr := s.St.DeleteActivationEdge(ctx, dir[0], dir[1], "feedback_cooccur")
			if derr != nil {
				return summary, derr
			}
			if ok {
				deletedAny = true
			}
		}
		if !deletedAny {
			continue
		}
		changedAny = true
		summary["removed"]++
		summary["feedback_removed"]++
		_ = s.audit(ctx, "system", auditActivationFeedbackEdgeRemoved, "activation_edge", p.A+"<->"+p.B, "", "allow",
			fmt.Sprintf("pair=%s<->%s previous_weight=%.6f reason=no_positive_evidence", p.A, p.B, prev.Weight))
	}

	if changedAny {
		s.invalidateActivation()
	}
	return summary, nil
}
