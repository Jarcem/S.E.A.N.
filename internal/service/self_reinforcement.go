package service

import (
	"context"
	"strings"
	"time"

	"github.com/Jarcem/S.E.A.N/internal/domain"
)

// R-11 self-reinforcement guard modes.
//
// The guard prevents an agent session from reinforcing its own unverified
// (provisional/observed) knowledge. Its behaviour is reported explicitly so a
// missing session id can never silently bypass the guard:
//
//   - off:      activation scope has self_reinforcement_guard disabled; no
//     filtering and marker "off".
//   - applied:  guard enabled and a session id was supplied; own-session
//     unverified knowledge is excluded from base results, activation
//     seeds and activation-only paths. Active (verified) own knowledge
//     may still be returned.
//   - degraded: guard enabled but no session id was supplied; fail-safe returns
//     only active knowledge (all provisional/observed knowledge is
//     excluded from base and activation paths) and sets the degraded
//     marker. Callers should treat this as a degraded response.
const (
	selfReinforcementOff      = "off"
	selfReinforcementApplied  = "applied"
	selfReinforcementDegraded = "degraded"
)

type selfReinforcementMode int

const (
	srgOff selfReinforcementMode = iota
	srgApplied
	srgDegraded
)

func (m selfReinforcementMode) marker() string {
	switch m {
	case srgApplied:
		return selfReinforcementApplied
	case srgDegraded:
		return selfReinforcementDegraded
	default:
		return selfReinforcementOff
	}
}

func selfReinforcementModeFor(guardEnabled bool, sessionID string) selfReinforcementMode {
	if !guardEnabled {
		return srgOff
	}
	if strings.TrimSpace(sessionID) != "" {
		return srgApplied
	}
	return srgDegraded
}

// selfReinforcementMarkerFor resolves the guard marker for a scope without
// running a search (used by endpoints that reuse search paths but do not return
// a full SearchResponse, such as Wiki-Hint).
func (s *Service) selfReinforcementMarkerFor(ctx context.Context, projectID, knowledgeDomain, sessionID string) string {
	acfg, err := s.effectiveActivation(ctx, projectID, knowledgeDomain)
	if err != nil {
		return selfReinforcementOff
	}
	return selfReinforcementModeFor(acfg.SelfReinforcementGuard, sessionID).marker()
}

// excludes reports whether knowledge k must be hidden from this search for the
// given session id. Unverified means any status other than active (provisional
// or observed); active knowledge is verified and always eligible.
func (m selfReinforcementMode) excludes(k domain.Knowledge, sessionID string) bool {
	switch m {
	case srgDegraded:
		return k.Status != "active"
	case srgApplied:
		return k.Status != "active" && strings.TrimSpace(k.SourceSessionID) != "" && k.SourceSessionID == sessionID
	default:
		return false
	}
}

// applySelfReinforcementResponse stamps the guard flags and JSON marker on a
// search response (including empty/early responses).
func applySelfReinforcementResponse(resp *SearchResponse, mode selfReinforcementMode) *SearchResponse {
	if resp == nil {
		resp = &SearchResponse{Results: []SearchItem{}}
	}
	resp.SelfReinforcementGuardApplied = mode != srgOff
	resp.SelfReinforcementDegraded = mode == srgDegraded
	resp.SelfReinforcement = mode.marker()
	return resp
}

func emptySearchResponse(mode selfReinforcementMode) *SearchResponse {
	return applySelfReinforcementResponse(&SearchResponse{Results: []SearchItem{}, Total: 0, HasMore: false}, mode)
}

// activationAllowedWithGuard wraps activationAllowed with the self-reinforcement
// predicate so activation propagation cannot seed, route through, or surface an
// excluded own-session/unverified knowledge node.
func (s *Service) activationAllowedWithGuard(ctx context.Context, aclIDs []string, projectID, knowledgeDomain, postID string, now time.Time, mode selfReinforcementMode, sessionID string) func(string) bool {
	base := s.activationAllowed(ctx, aclIDs, projectID, knowledgeDomain, postID, now)
	if mode == srgOff {
		return base
	}
	cache := make(map[string]bool)
	return func(id string) bool {
		if v, ok := cache[id]; ok {
			return v
		}
		ok := base(id)
		if ok {
			if k, err := s.St.GetKnowledge(ctx, id); err == nil {
				ok = !mode.excludes(k, sessionID)
			} else {
				ok = false
			}
		}
		cache[id] = ok
		return ok
	}
}
