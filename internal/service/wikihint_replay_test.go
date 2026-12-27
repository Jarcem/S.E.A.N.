package service

import (
	"context"
	"reflect"
	"strings"
	"testing"

	"github.com/Jarcem/S.E.A.N/internal/backend"
	"github.com/Jarcem/S.E.A.N/internal/domain"
	"github.com/Jarcem/S.E.A.N/internal/store"
)

type wikiHintMetrics struct {
	hintTotal int
	hintError int
}

func (m *wikiHintMetrics) IncLabeled(name string, labels map[string]string) {
	switch name {
	case "wiki_hint_total":
		m.hintTotal++
	case "wiki_hint_error_total":
		m.hintError++
	}
}

func (m *wikiHintMetrics) ObserveHistogram(name string, labels map[string]string, ms float64) {}

func (m *wikiHintMetrics) SetGauge(name string, v int64) {}

func countWikiHintAudits(t *testing.T, st *store.Store) int {
	t.Helper()
	events, err := st.ListAudit(context.Background(), 500, 0)
	if err != nil {
		t.Fatalf("list audit: %v", err)
	}
	n := 0
	for _, e := range events {
		if e.Action == "agent_wiki_hint" {
			n++
		}
	}
	return n
}

// TestWikiHintReplayDoesNotLeakAcrossACLs covers the session/turn replay cache:
// the cache is keyed by session_id+turn_id rather than by API key, so a caller
// that cannot read all cached hints must not inherit the victim's hint_id or
// cached content. It falls back to a fresh, correctly-scoped search (with its
// own new hint id, audit event and metric) while the owner's cached exposure is
// preserved for idempotent replay.
func TestWikiHintReplayDoesNotLeakAcrossACLs(t *testing.T) {
	ctx := context.Background()
	s, st, acl := testService(t)
	seedGovernanceKnowledge(t, st, governanceFixture{
		id: "wh_replay_b", acl: "acl-b", project: "proj", domain: "delivery",
	})
	fake := &governanceFakeBackend{hits: []backend.SearchHit{governanceSearchHit("wh_replay_b", 0.9, 0.8)}}
	s.Search = fake
	metrics := &wikiHintMetrics{}
	s.AttachMetrics(metrics)

	in := WikiHintInput{
		Query: "wiki hint replay query", SessionID: "sess-replay", TurnID: "turn-1",
		ProjectID: "proj", KnowledgeDomain: "delivery", Limit: 5, Platform: "test",
	}

	first, err := s.WikiHint(ctx, in, []string{"acl-b"}, "key_b")
	if err != nil {
		t.Fatalf("initial WikiHint: %v", err)
	}
	if len(first.Hints) != 1 || first.Hints[0].KnowledgeID != "wh_replay_b" {
		t.Fatalf("initial hints = %+v, want wh_replay_b", first.Hints)
	}
	if first.HintID == "" || fake.calls != 1 {
		t.Fatalf("initial hint id=%q backend calls=%d", first.HintID, fake.calls)
	}
	if metrics.hintTotal != 1 || countWikiHintAudits(t, st) != 1 {
		t.Fatalf("initial metrics=%+v audits=%d, want 1/1", metrics, countWikiHintAudits(t, st))
	}

	// A different key bound to another ACL replays the same session/turn. It
	// must not receive the victim's hint id, hints, or hint text; instead it
	// gets a fresh (empty) scoped response with its own hint id and is audited.
	foreign, err := s.WikiHint(ctx, in, []string{acl}, "key_a")
	if err != nil {
		t.Fatalf("foreign replay WikiHint: %v", err)
	}
	if len(foreign.Hints) != 0 {
		t.Fatalf("foreign replay leaked hints: %+v", foreign.Hints)
	}
	if foreign.HintText != "" {
		t.Fatalf("foreign replay leaked hint text: %q", foreign.HintText)
	}
	if foreign.HintID == "" || foreign.HintID == first.HintID {
		t.Fatalf("foreign fallback must get a new hint id: first=%q foreign=%q", first.HintID, foreign.HintID)
	}
	if strings.Contains(foreign.HintText, first.HintID) || strings.Contains(foreign.HintText, "wh_replay_b") {
		t.Fatalf("foreign fallback leaked victim cache: %q", foreign.HintText)
	}
	if fake.calls != 2 {
		t.Fatalf("foreign fallback backend calls = %d, want 2", fake.calls)
	}
	if metrics.hintTotal != 2 || countWikiHintAudits(t, st) != 2 {
		t.Fatalf("foreign fallback metrics=%+v audits=%d, want 2/2 (replay must not skip audit/metrics)", metrics, countWikiHintAudits(t, st))
	}

	// The owning key can still replay its own cached hint unchanged, without
	// another backend call or extra audit event.
	own, err := s.WikiHint(ctx, in, []string{"acl-b"}, "key_b")
	if err != nil {
		t.Fatalf("own replay WikiHint: %v", err)
	}
	if len(own.Hints) != 1 || own.Hints[0].KnowledgeID != "wh_replay_b" {
		t.Fatalf("own replay hints = %+v, want wh_replay_b", own.Hints)
	}
	if own.HintID != first.HintID {
		t.Fatalf("own replay hint id = %q, want %q", own.HintID, first.HintID)
	}
	if !reflect.DeepEqual(own.Hints, first.Hints) || own.HintText != first.HintText {
		t.Fatalf("own replay changed: first=%+v/%q own=%+v/%q", first.Hints, first.HintText, own.Hints, own.HintText)
	}
	if fake.calls != 2 {
		t.Fatalf("own replay called backend: calls = %d, want 2", fake.calls)
	}
	if metrics.hintTotal != 2 || countWikiHintAudits(t, st) != 2 {
		t.Fatalf("own replay changed metrics/audit: metrics=%+v audits=%d", metrics, countWikiHintAudits(t, st))
	}
}

// TestWikiHintReplayPartialVisibilityFallsBackToFresh covers a caller that can
// see only some cached hints: it must not get the victim hint id or a partial
// cached replay, but a fresh scoped response with its own hint id.
func TestWikiHintReplayPartialVisibilityFallsBackToFresh(t *testing.T) {
	ctx := context.Background()
	s, st, acl := testService(t)
	seedGovernanceKnowledge(t, st, governanceFixture{id: "wh_shared", acl: acl, project: "proj", domain: "delivery"})
	seedGovernanceKnowledge(t, st, governanceFixture{id: "wh_secret", acl: "acl-secret", project: "proj", domain: "delivery"})
	fake := &governanceFakeBackend{hits: []backend.SearchHit{
		governanceSearchHit("wh_shared", 0.9, 0.8),
		governanceSearchHit("wh_secret", 0.9, 0.8),
	}}
	s.Search = fake
	metrics := &wikiHintMetrics{}
	s.AttachMetrics(metrics)
	in := WikiHintInput{
		Query: "partial wiki hint", SessionID: "sess-partial", TurnID: "turn-2",
		ProjectID: "proj", KnowledgeDomain: "delivery", Limit: 5, Platform: "test",
	}

	// Victim key may read both ACLs and receives two hints.
	first, err := s.WikiHint(ctx, in, []string{acl, "acl-secret"}, "key_victim")
	if err != nil {
		t.Fatalf("initial WikiHint: %v", err)
	}
	if len(first.Hints) != 2 {
		t.Fatalf("initial hints = %+v, want both", first.Hints)
	}
	firstIDs := map[string]bool{}
	for _, h := range first.Hints {
		firstIDs[h.KnowledgeID] = true
	}
	if !firstIDs["wh_shared"] || !firstIDs["wh_secret"] {
		t.Fatalf("initial hints = %+v, want wh_shared and wh_secret", first.Hints)
	}

	// Caller bound only to the default ACL sees one of the two cached items and
	// must fall back to a fresh search under its own scope.
	foreign, err := s.WikiHint(ctx, in, []string{acl}, "key_limited")
	if err != nil {
		t.Fatalf("foreign WikiHint: %v", err)
	}
	if foreign.HintID == "" || foreign.HintID == first.HintID {
		t.Fatalf("partial-visibility caller inherited victim hint id: first=%q foreign=%q", first.HintID, foreign.HintID)
	}
	if len(foreign.Hints) != 1 || foreign.Hints[0].KnowledgeID != "wh_shared" {
		t.Fatalf("foreign hints = %+v, want only wh_shared", foreign.Hints)
	}
	if strings.Contains(foreign.HintText, "wh_secret") || strings.Contains(foreign.HintText, first.HintID) {
		t.Fatalf("foreign fresh response leaked victim cache: %q", foreign.HintText)
	}
	if fake.calls != 2 {
		t.Fatalf("backend calls = %d, want 2 (initial + fresh fallback)", fake.calls)
	}
	if metrics.hintTotal != 2 {
		t.Fatalf("metrics hint total = %d, want 2", metrics.hintTotal)
	}

	// Victim still replays its own two hints after the foreign fallback.
	own, err := s.WikiHint(ctx, in, []string{acl, "acl-secret"}, "key_victim")
	if err != nil {
		t.Fatalf("victim replay WikiHint: %v", err)
	}
	if own.HintID != first.HintID || len(own.Hints) != 2 || !reflect.DeepEqual(own.Hints, first.Hints) || own.HintText != first.HintText {
		t.Fatalf("victim replay changed after foreign fallback: first=%+v/%q own=%+v/%q", first.Hints, first.HintText, own.Hints, own.HintText)
	}
	if fake.calls != 2 {
		t.Fatalf("victim replay called backend: calls = %d, want 2", fake.calls)
	}
}

// TestWikiHintReplayRebuildsStaleContentFromCurrentRecord verifies cached
// hints are rebuilt from current knowledge records, so an edit/redaction is
// reflected on replay while same-owner replay stays idempotent.
func TestWikiHintReplayRebuildsStaleContentFromCurrentRecord(t *testing.T) {
	ctx := context.Background()
	s, st, acl := testService(t)
	seedGovernanceKnowledge(t, st, governanceFixture{id: "wh_stale", acl: acl, project: "proj", domain: "delivery"})
	fake := &governanceFakeBackend{hits: []backend.SearchHit{governanceSearchHit("wh_stale", 0.9, 0.8)}}
	s.Search = fake
	in := WikiHintInput{
		Query: "stale wiki hint", SessionID: "sess-stale", TurnID: "turn-3",
		ProjectID: "proj", KnowledgeDomain: "delivery", Limit: 5, Platform: "test",
	}

	first, err := s.WikiHint(ctx, in, []string{acl}, "key_owner")
	if err != nil {
		t.Fatalf("initial WikiHint: %v", err)
	}
	if len(first.Hints) != 1 || first.Hints[0].Title != "title wh_stale" || first.Hints[0].SummaryShort != "summary wh_stale" {
		t.Fatalf("unexpected initial hints: %+v", first.Hints)
	}

	// Redact the authoritative record after the hint was cached.
	k, err := st.GetKnowledge(ctx, "wh_stale")
	if err != nil {
		t.Fatalf("get knowledge: %v", err)
	}
	k.Title = "redacted title"
	k.Summary = "redacted summary with sensitive detail removed"
	k.Version++
	k.UpdatedAt = domain.Now()
	if err := st.UpdateKnowledge(ctx, k, "admin"); err != nil {
		t.Fatalf("update knowledge: %v", err)
	}

	replay, err := s.WikiHint(ctx, in, []string{acl}, "key_owner")
	if err != nil {
		t.Fatalf("replay WikiHint: %v", err)
	}
	if fake.calls != 1 {
		t.Fatalf("same-owner replay called backend: calls = %d, want 1", fake.calls)
	}
	if replay.HintID != first.HintID {
		t.Fatalf("same-owner replay hint id = %q, want %q", replay.HintID, first.HintID)
	}
	if len(replay.Hints) != 1 {
		t.Fatalf("replay hints = %+v, want 1", replay.Hints)
	}
	h := replay.Hints[0]
	if h.Title != "redacted title" {
		t.Errorf("replay title = %q, want redacted title", h.Title)
	}
	if h.SummaryShort != "redacted summary with sensitive detail removed" {
		t.Errorf("replay summary = %q, want redacted summary", h.SummaryShort)
	}
	if strings.Contains(replay.HintText, "title wh_stale") || strings.Contains(replay.HintText, "summary wh_stale") {
		t.Errorf("replay leaked stale cached content: %q", replay.HintText)
	}
	if !strings.Contains(replay.HintText, "redacted title") || !strings.Contains(replay.HintText, "redacted summary") {
		t.Errorf("replay did not reflect current record in hint text: %q", replay.HintText)
	}
}

// TestWikiHintReplayFallsBackWhenCachedItemBecomesUnreadable verifies a cache
// whose record no longer passes the governance predicate (e.g. rejected status)
// is not replayed to anyone; the caller gets a fresh scoped response with a new
// hint id and no stale text.
func TestWikiHintReplayFallsBackWhenCachedItemBecomesUnreadable(t *testing.T) {
	ctx := context.Background()
	s, st, acl := testService(t)
	seedGovernanceKnowledge(t, st, governanceFixture{id: "wh_revoked", acl: acl, project: "proj", domain: "delivery"})
	fake := &governanceFakeBackend{hits: []backend.SearchHit{governanceSearchHit("wh_revoked", 0.9, 0.8)}}
	s.Search = fake
	in := WikiHintInput{
		Query: "revoked wiki hint", SessionID: "sess-revoked", TurnID: "turn-4",
		ProjectID: "proj", KnowledgeDomain: "delivery", Limit: 5, Platform: "test",
	}
	first, err := s.WikiHint(ctx, in, []string{acl}, "key_owner")
	if err != nil {
		t.Fatalf("initial WikiHint: %v", err)
	}
	if len(first.Hints) != 1 {
		t.Fatalf("initial hints = %+v, want 1", first.Hints)
	}

	k, err := st.GetKnowledge(ctx, "wh_revoked")
	if err != nil {
		t.Fatalf("get knowledge: %v", err)
	}
	k.Status = "rejected"
	k.Version++
	k.UpdatedAt = domain.Now()
	if err := st.UpdateKnowledge(ctx, k, "admin"); err != nil {
		t.Fatalf("update knowledge: %v", err)
	}

	replay, err := s.WikiHint(ctx, in, []string{acl}, "key_owner")
	if err != nil {
		t.Fatalf("replay WikiHint: %v", err)
	}
	if replay.HintID == "" || replay.HintID == first.HintID {
		t.Fatalf("unreadable cache replay must get a fresh hint id: first=%q replay=%q", first.HintID, replay.HintID)
	}
	if len(replay.Hints) != 0 || replay.HintText != "" {
		t.Fatalf("unreadable cached item leaked: hints=%+v text=%q", replay.Hints, replay.HintText)
	}
	if fake.calls != 2 {
		t.Fatalf("fallback backend calls = %d, want 2", fake.calls)
	}
}

// TestWikiHintReplaySameOwnerIdempotent verifies the regular same-key replay
// path is unchanged: same hint id, hints and hint text with no extra search.
func TestWikiHintReplaySameOwnerIdempotent(t *testing.T) {
	ctx := context.Background()
	s, st, acl := testService(t)
	seedGovernanceKnowledge(t, st, governanceFixture{id: "wh_own_a", acl: acl, project: "proj", domain: "delivery"})
	seedGovernanceKnowledge(t, st, governanceFixture{id: "wh_own_b", acl: acl, project: "proj", domain: "delivery"})
	fake := &governanceFakeBackend{hits: []backend.SearchHit{
		governanceSearchHit("wh_own_a", 0.9, 0.8),
		governanceSearchHit("wh_own_b", 0.9, 0.8),
	}}
	s.Search = fake
	metrics := &wikiHintMetrics{}
	s.AttachMetrics(metrics)
	in := WikiHintInput{
		Query: "owner idempotent hint", SessionID: "sess-owner", TurnID: "turn-5",
		ProjectID: "proj", KnowledgeDomain: "delivery", Limit: 5, Platform: "test",
	}

	first, err := s.WikiHint(ctx, in, []string{acl}, "key_owner")
	if err != nil {
		t.Fatalf("initial WikiHint: %v", err)
	}
	if len(first.Hints) != 2 || first.HintID == "" || fake.calls != 1 {
		t.Fatalf("initial response unexpected: hints=%+v calls=%d", first.Hints, fake.calls)
	}
	replay, err := s.WikiHint(ctx, in, []string{acl}, "key_owner")
	if err != nil {
		t.Fatalf("replay WikiHint: %v", err)
	}
	if replay.HintID != first.HintID {
		t.Fatalf("replay hint id = %q, want %q", replay.HintID, first.HintID)
	}
	if !reflect.DeepEqual(replay.Hints, first.Hints) || replay.HintText != first.HintText {
		t.Fatalf("same-owner replay changed: first=%+v/%q replay=%+v/%q", first.Hints, first.HintText, replay.Hints, replay.HintText)
	}
	if fake.calls != 1 {
		t.Fatalf("same-owner replay called backend: calls = %d, want 1", fake.calls)
	}
	if metrics.hintTotal != 1 || countWikiHintAudits(t, st) != 1 {
		t.Fatalf("same-owner replay changed metrics/audit: metrics=%+v audits=%d", metrics, countWikiHintAudits(t, st))
	}
}
