package service

import (
	"context"
	"math"
	"testing"

	"github.com/Jarcem/S.E.A.N/internal/backend"
	"github.com/Jarcem/S.E.A.N/internal/domain"
)

// R-11 self-reinforcement guard: flagged modes, fail-safe degradation without a
// session id, own-session unverified exclusion, scope toggle and both search
// paths (base results + activation seeds/activation-only).

func TestSelfReinforcementGuardAppliedFlag(t *testing.T) {
	ctx := context.Background()
	s, _, acl := testService(t)
	// Make one active (searchable) item so the guard flag path is exercised.
	s.MVP.ObservationHours = 0
	if _, err := s.ProposeKnowledge(ctx, ProposeInput{Title: "Guard probe", Summary: "Knowledge used to verify the self-reinforcement guard flag.", ProjectID: "proj", KnowledgeDomain: "notes", SourceType: "manual", Confidence: 0.99, Evidence: testProposalEvidence()}, "key", acl); err != nil {
		t.Fatal(err)
	}

	r1, err := s.SearchKnowledge(ctx, "guard probe", SearchOptions{TopK: 5, SessionID: "sess-1"}, []string{acl})
	if err != nil {
		t.Fatal(err)
	}
	if !r1.SelfReinforcementGuardApplied || r1.SelfReinforcementDegraded || r1.SelfReinforcement != selfReinforcementApplied {
		t.Fatalf("guard with session: applied=%v degraded=%v marker=%q, want applied/not-degraded", r1.SelfReinforcementGuardApplied, r1.SelfReinforcementDegraded, r1.SelfReinforcement)
	}

	// Without a session id the guard must not silently bypass: it fails safe
	// (active-only) and reports the explicit degraded marker.
	r2, err := s.SearchKnowledge(ctx, "guard probe", SearchOptions{TopK: 5}, []string{acl})
	if err != nil {
		t.Fatal(err)
	}
	if !r2.SelfReinforcementGuardApplied || !r2.SelfReinforcementDegraded || r2.SelfReinforcement != selfReinforcementDegraded {
		t.Fatalf("guard without session: applied=%v degraded=%v marker=%q, want applied+degraded", r2.SelfReinforcementGuardApplied, r2.SelfReinforcementDegraded, r2.SelfReinforcement)
	}
	if len(r2.Results) != 1 || r2.Results[0].KnowledgeID != r1.Results[0].KnowledgeID {
		t.Fatalf("degraded search should still return active knowledge, got %+v", r2.Results)
	}
}

func TestSelfReinforcementGuardNoSessionExcludesProvisional(t *testing.T) {
	ctx := context.Background()
	s, st, acl := testService(t)
	activeSummary := "Guard probe verified deployment rule."
	seedGovernanceKnowledge(t, st, governanceFixture{id: "g_active_own", acl: acl, project: "proj", domain: "delivery", content: activeSummary, sourceSession: "sess-A"})
	seedGovernanceKnowledge(t, st, governanceFixture{id: "g_active_other", acl: acl, project: "proj", domain: "delivery", content: activeSummary, sourceSession: "sess-other"})
	seedGovernanceKnowledge(t, st, governanceFixture{id: "g_prov_own", acl: acl, project: "proj", domain: "delivery", status: "provisional", content: "Guard probe own provisional rule.", sourceSession: "sess-A"})
	seedGovernanceKnowledge(t, st, governanceFixture{id: "g_prov_other", acl: acl, project: "proj", domain: "delivery", status: "provisional", content: activeSummary, sourceSession: "sess-other"})
	seedGovernanceKnowledge(t, st, governanceFixture{id: "g_obs_own", acl: acl, project: "proj", domain: "delivery", status: "observed", content: "Guard probe observed rule.", sourceSession: "sess-A"})
	off := false
	baseOpts := SearchOptions{TopK: 20, ProjectID: "proj", KnowledgeDomain: "delivery", ActivationEnabled: &off}

	// No session: fail-safe returns only active knowledge and flags degraded.
	r0, err := s.SearchKnowledge(ctx, "Guard probe", baseOpts, []string{acl})
	if err != nil {
		t.Fatal(err)
	}
	got0 := searchResultIDSet(r0)
	for _, id := range []string{"g_active_own", "g_active_other"} {
		if _, ok := got0[id]; !ok {
			t.Fatalf("degraded search missing active knowledge %s: %v", id, searchResultIDs(r0))
		}
	}
	for _, id := range []string{"g_prov_own", "g_prov_other", "g_obs_own"} {
		if _, ok := got0[id]; ok {
			t.Fatalf("degraded search must exclude unverified knowledge %s: %v", id, searchResultIDs(r0))
		}
	}
	if !r0.SelfReinforcementGuardApplied || !r0.SelfReinforcementDegraded || r0.SelfReinforcement != selfReinforcementDegraded {
		t.Fatalf("no-session guard flags = applied:%v degraded:%v marker:%q", r0.SelfReinforcementGuardApplied, r0.SelfReinforcementDegraded, r0.SelfReinforcement)
	}

	// Session A: own-session unverified is excluded from base results, other
	// session's provisional remains (down-weighted), active own remains.
	optsA := baseOpts
	optsA.SessionID = "sess-A"
	rA, err := s.SearchKnowledge(ctx, "Guard probe", optsA, []string{acl})
	if err != nil {
		t.Fatal(err)
	}
	gotA := searchResultIDSet(rA)
	for _, id := range []string{"g_active_own", "g_active_other", "g_prov_other"} {
		if _, ok := gotA[id]; !ok {
			t.Fatalf("session A result missing %s: %v", id, searchResultIDs(rA))
		}
	}
	for _, id := range []string{"g_prov_own", "g_obs_own"} {
		if _, ok := gotA[id]; ok {
			t.Fatalf("session A must exclude own unverified %s: %v", id, searchResultIDs(rA))
		}
	}
	if !rA.SelfReinforcementGuardApplied || rA.SelfReinforcementDegraded || rA.SelfReinforcement != selfReinforcementApplied {
		t.Fatalf("session A guard flags = applied:%v degraded:%v marker:%q", rA.SelfReinforcementGuardApplied, rA.SelfReinforcementDegraded, rA.SelfReinforcement)
	}
	// Other-session provisional is down-weighted relative to an identical active
	// item (same content/scope, activation disabled) and marked by its status.
	lowFactor, _ := s.governanceForSearch(ctx)
	activeScore := gotA["g_active_other"].Score
	provScore := gotA["g_prov_other"].Score
	if activeScore <= 0 || provScore <= 0 {
		t.Fatalf("scores must be positive: active=%v provisional=%v", activeScore, provScore)
	}
	if want := activeScore * lowFactor; math.Abs(provScore-want) > 1e-9 {
		t.Errorf("other-session provisional score = %v, want active score %v * lowFactor %v = %v", provScore, activeScore, lowFactor, want)
	}
	if gotA["g_prov_other"].Status != "provisional" {
		t.Errorf("other-session provisional status = %q, want provisional", gotA["g_prov_other"].Status)
	}

	// Session isolation: the other session now hides its own provisional and can
	// see session A's provisional instead.
	optsOther := baseOpts
	optsOther.SessionID = "sess-other"
	rOther, err := s.SearchKnowledge(ctx, "Guard probe", optsOther, []string{acl})
	if err != nil {
		t.Fatal(err)
	}
	gotOther := searchResultIDSet(rOther)
	if _, ok := gotOther["g_prov_own"]; !ok {
		t.Fatalf("sess-other should see session A's provisional: %v", searchResultIDs(rOther))
	}
	if _, ok := gotOther["g_prov_other"]; ok {
		t.Fatalf("sess-other must not see its own provisional: %v", searchResultIDs(rOther))
	}
	if _, ok := gotOther["g_active_other"]; !ok {
		t.Fatalf("sess-other should still see its active knowledge: %v", searchResultIDs(rOther))
	}
}

func TestSelfReinforcementGuardDisabledByScope(t *testing.T) {
	ctx := context.Background()
	s, st, acl := testService(t)
	seedGovernanceKnowledge(t, st, governanceFixture{id: "g_off_active", acl: acl, project: "proj", domain: "delivery", content: "Guard probe disabled scope active."})
	seedGovernanceKnowledge(t, st, governanceFixture{id: "g_off_prov", acl: acl, project: "proj", domain: "delivery", status: "provisional", content: "Guard probe disabled scope provisional.", sourceSession: "sess-A"})

	// Disable the guard on the project scope only; the global default stays on.
	acfg, err := st.EnsureActivationConfig(ctx, "project", "proj")
	if err != nil {
		t.Fatal(err)
	}
	acfg.SelfReinforcementGuard = false
	if err := st.UpdateActivationConfig(ctx, acfg); err != nil {
		t.Fatal(err)
	}
	s.invalidateActivation()

	off := false
	for _, sessionID := range []string{"", "sess-A"} {
		opts := SearchOptions{TopK: 20, ProjectID: "proj", KnowledgeDomain: "delivery", SessionID: sessionID, ActivationEnabled: &off}
		resp, err := s.SearchKnowledge(ctx, "Guard probe", opts, []string{acl})
		if err != nil {
			t.Fatal(err)
		}
		got := searchResultIDSet(resp)
		if _, ok := got["g_off_prov"]; !ok {
			t.Fatalf("guard disabled (session=%q) must not filter provisional knowledge: %v", sessionID, searchResultIDs(resp))
		}
		if resp.SelfReinforcementGuardApplied || resp.SelfReinforcementDegraded || resp.SelfReinforcement != selfReinforcementOff {
			t.Fatalf("guard disabled (session=%q) flags = applied:%v degraded:%v marker:%q, want off", sessionID, resp.SelfReinforcementGuardApplied, resp.SelfReinforcementDegraded, resp.SelfReinforcement)
		}
	}
}

func TestWikiHintSelfReinforcementMarkerAndFailSafe(t *testing.T) {
	ctx := context.Background()
	s, st, acl := testService(t)
	seedGovernanceKnowledge(t, st, governanceFixture{id: "gh_active", acl: acl, project: "proj", domain: "delivery", content: "Guard hint active verified rule."})
	seedGovernanceKnowledge(t, st, governanceFixture{id: "gh_prov", acl: acl, project: "proj", domain: "delivery", status: "provisional", content: "Guard hint provisional unverified rule.", sourceSession: "sess-A"})

	// No session: Wiki-Hint inherits the degraded fail-safe and reports it.
	res0, err := s.WikiHint(ctx, WikiHintInput{Query: "Guard hint", ProjectID: "proj", KnowledgeDomain: "delivery", Limit: 5, Platform: "test"}, []string{acl}, "key_test")
	if err != nil {
		t.Fatalf("WikiHint without session: %v", err)
	}
	if res0.SelfReinforcement != selfReinforcementDegraded {
		t.Fatalf("WikiHint no-session marker = %q, want degraded", res0.SelfReinforcement)
	}
	for _, h := range res0.Hints {
		if h.KnowledgeID == "gh_prov" {
			t.Fatalf("WikiHint degraded mode leaked provisional hint: %+v", res0.Hints)
		}
	}
	if len(res0.Hints) != 1 || res0.Hints[0].KnowledgeID != "gh_active" {
		t.Fatalf("WikiHint degraded hints = %+v, want only gh_active", res0.Hints)
	}

	// Session A: own-session provisional is excluded, marker applied.
	optsA := WikiHintInput{Query: "Guard hint", SessionID: "sess-A", TurnID: "turn-guard-1", ProjectID: "proj", KnowledgeDomain: "delivery", Limit: 5, Platform: "test"}
	resA, err := s.WikiHint(ctx, optsA, []string{acl}, "key_test")
	if err != nil {
		t.Fatalf("WikiHint with session: %v", err)
	}
	if resA.SelfReinforcement != selfReinforcementApplied {
		t.Fatalf("WikiHint session marker = %q, want applied", resA.SelfReinforcement)
	}
	for _, h := range resA.Hints {
		if h.KnowledgeID == "gh_prov" {
			t.Fatalf("WikiHint session A leaked own provisional hint: %+v", resA.Hints)
		}
	}
}

func TestSelfReinforcementGuardActivationPathsLanceDB(t *testing.T) {
	ctx := context.Background()
	s, st, acl := testService(t)
	seed := seedGovernanceKnowledge(t, st, governanceFixture{id: "ga_seed", acl: acl, project: "proj", domain: "delivery", content: "activation guard seed"})
	targetActive := seedGovernanceKnowledge(t, st, governanceFixture{id: "ga_active", acl: acl, project: "proj", domain: "delivery"})
	targetOwn := seedGovernanceKnowledge(t, st, governanceFixture{id: "ga_own_prov", acl: acl, project: "proj", domain: "delivery", status: "provisional", sourceSession: "sess-A"})
	targetOther := seedGovernanceKnowledge(t, st, governanceFixture{id: "ga_other_prov", acl: acl, project: "proj", domain: "delivery", status: "provisional", sourceSession: "sess-other"})
	for _, dst := range []string{targetActive.ID, targetOwn.ID, targetOther.ID} {
		if err := st.UpsertActivationEdge(ctx, domain.ActivationEdge{SrcID: seed.ID, DstID: dst, EdgeType: "explicit_link", Weight: 0.8, Source: "test"}); err != nil {
			t.Fatalf("upsert activation edge %s -> %s: %v", seed.ID, dst, err)
		}
	}
	setActivationThreshold(t, st, 0.3)
	s.invalidateActivation()
	// Only the active seed is a raw hit; targets are reachable solely through
	// spreading activation and must still obey the self-reinforcement guard.
	s.Search = &governanceFakeBackend{hits: []backend.SearchHit{governanceSearchHit(seed.ID, 0.9, 0.8)}}

	// Session A: own-session provisional target is excluded from activation
	// seeds/activation-only results; active target and other-session provisional
	// remain.
	rA, err := s.SearchKnowledge(ctx, "activation guard query", SearchOptions{TopK: 20, ProjectID: "proj", KnowledgeDomain: "delivery", SessionID: "sess-A"}, []string{acl})
	if err != nil {
		t.Fatal(err)
	}
	gotA := searchResultIDSet(rA)
	for _, id := range []string{seed.ID, targetActive.ID, targetOther.ID} {
		if _, ok := gotA[id]; !ok {
			t.Fatalf("session A activation search missing %s: %v", id, searchResultIDs(rA))
		}
	}
	if _, ok := gotA[targetOwn.ID]; ok {
		t.Fatalf("session A activation search leaked own provisional %s: %v", targetOwn.ID, searchResultIDs(rA))
	}
	if !rA.SelfReinforcementGuardApplied || rA.SelfReinforcementDegraded || rA.SelfReinforcement != selfReinforcementApplied {
		t.Fatalf("session A activation guard marker = %q (applied=%v degraded=%v)", rA.SelfReinforcement, rA.SelfReinforcementGuardApplied, rA.SelfReinforcementDegraded)
	}

	// No session: degraded fail-safe excludes every provisional activation target.
	r0, err := s.SearchKnowledge(ctx, "activation guard query", SearchOptions{TopK: 20, ProjectID: "proj", KnowledgeDomain: "delivery"}, []string{acl})
	if err != nil {
		t.Fatal(err)
	}
	got0 := searchResultIDSet(r0)
	for _, id := range []string{seed.ID, targetActive.ID} {
		if _, ok := got0[id]; !ok {
			t.Fatalf("degraded activation search missing active result %s: %v", id, searchResultIDs(r0))
		}
	}
	for _, id := range []string{targetOwn.ID, targetOther.ID} {
		if _, ok := got0[id]; ok {
			t.Fatalf("degraded activation search leaked provisional %s: %v", id, searchResultIDs(r0))
		}
	}
	if !r0.SelfReinforcementGuardApplied || !r0.SelfReinforcementDegraded || r0.SelfReinforcement != selfReinforcementDegraded {
		t.Fatalf("degraded activation guard marker = %q (applied=%v degraded=%v)", r0.SelfReinforcement, r0.SelfReinforcementGuardApplied, r0.SelfReinforcementDegraded)
	}

	// Session isolation on the activation path: sess-other hides its own
	// provisional but sees session A's provisional target.
	rOther, err := s.SearchKnowledge(ctx, "activation guard query", SearchOptions{TopK: 20, ProjectID: "proj", KnowledgeDomain: "delivery", SessionID: "sess-other"}, []string{acl})
	if err != nil {
		t.Fatal(err)
	}
	gotOther := searchResultIDSet(rOther)
	if _, ok := gotOther[targetOwn.ID]; !ok {
		t.Fatalf("sess-other activation search should include session A provisional: %v", searchResultIDs(rOther))
	}
	if _, ok := gotOther[targetOther.ID]; ok {
		t.Fatalf("sess-other activation search leaked own provisional: %v", searchResultIDs(rOther))
	}
}

func TestSelfReinforcementGuardActivationPathEmbedded(t *testing.T) {
	ctx := context.Background()
	s, st, acl := testService(t)
	// The query token exists only in the seed so targets can only be reached via
	// spreading activation in the embedded path too.
	seed := seedGovernanceKnowledge(t, st, governanceFixture{id: "ge_seed", acl: acl, project: "proj", domain: "delivery", content: "zebraguardseedtoken unique anchor"})
	targetActive := seedGovernanceKnowledge(t, st, governanceFixture{id: "ge_active", acl: acl, project: "proj", domain: "delivery"})
	targetOwn := seedGovernanceKnowledge(t, st, governanceFixture{id: "ge_own_prov", acl: acl, project: "proj", domain: "delivery", status: "provisional", sourceSession: "sess-A"})
	targetOther := seedGovernanceKnowledge(t, st, governanceFixture{id: "ge_other_prov", acl: acl, project: "proj", domain: "delivery", status: "provisional", sourceSession: "sess-other"})
	for _, dst := range []string{targetActive.ID, targetOwn.ID, targetOther.ID} {
		if err := st.UpsertActivationEdge(ctx, domain.ActivationEdge{SrcID: seed.ID, DstID: dst, EdgeType: "explicit_link", Weight: 0.8, Source: "test"}); err != nil {
			t.Fatalf("upsert activation edge %s -> %s: %v", seed.ID, dst, err)
		}
	}
	setActivationThreshold(t, st, 0.3)
	s.invalidateActivation()

	// Embedded path (testService leaves s.Search nil).
	rA, err := s.SearchKnowledge(ctx, "zebraguardseedtoken", SearchOptions{TopK: 20, ProjectID: "proj", KnowledgeDomain: "delivery", SessionID: "sess-A"}, []string{acl})
	if err != nil {
		t.Fatal(err)
	}
	gotA := searchResultIDSet(rA)
	for _, id := range []string{seed.ID, targetActive.ID, targetOther.ID} {
		if _, ok := gotA[id]; !ok {
			t.Fatalf("embedded session A search missing %s: %v", id, searchResultIDs(rA))
		}
	}
	if _, ok := gotA[targetOwn.ID]; ok {
		t.Fatalf("embedded session A search leaked own provisional %s: %v", targetOwn.ID, searchResultIDs(rA))
	}
	if !rA.SelfReinforcementGuardApplied || rA.SelfReinforcementDegraded || rA.SelfReinforcement != selfReinforcementApplied {
		t.Fatalf("embedded session A guard marker = %q", rA.SelfReinforcement)
	}

	r0, err := s.SearchKnowledge(ctx, "zebraguardseedtoken", SearchOptions{TopK: 20, ProjectID: "proj", KnowledgeDomain: "delivery"}, []string{acl})
	if err != nil {
		t.Fatal(err)
	}
	got0 := searchResultIDSet(r0)
	for _, id := range []string{seed.ID, targetActive.ID} {
		if _, ok := got0[id]; !ok {
			t.Fatalf("embedded degraded search missing active result %s: %v", id, searchResultIDs(r0))
		}
	}
	for _, id := range []string{targetOwn.ID, targetOther.ID} {
		if _, ok := got0[id]; ok {
			t.Fatalf("embedded degraded search leaked provisional %s: %v", id, searchResultIDs(r0))
		}
	}
	if !r0.SelfReinforcementGuardApplied || !r0.SelfReinforcementDegraded || r0.SelfReinforcement != selfReinforcementDegraded {
		t.Fatalf("embedded degraded guard marker = %q", r0.SelfReinforcement)
	}

	// Embedded base-result path (activation off): session A hides its own
	// provisional but keeps the other-session provisional and active items.
	off := false
	rBase, err := s.SearchKnowledge(ctx, "zebraguardseedtoken", SearchOptions{TopK: 20, ProjectID: "proj", KnowledgeDomain: "delivery", SessionID: "sess-A", ActivationEnabled: &off}, []string{acl})
	if err != nil {
		t.Fatal(err)
	}
	if len(rBase.Results) == 0 {
		t.Fatal("embedded base search should return the seed")
	}
}
