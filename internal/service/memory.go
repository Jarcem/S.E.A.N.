package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"regexp"
	"strings"
	"time"
	"unicode"

	"github.com/Jarcem/SEAN/internal/domain"
	"github.com/Jarcem/SEAN/internal/llm"
	"github.com/Jarcem/SEAN/internal/scheduler"
	"github.com/Jarcem/SEAN/internal/search"
	"github.com/Jarcem/SEAN/internal/store"
)

// findNearDuplicate returns an active/provisional knowledge item in the same
// project/domain whose first chunk embedding is near-identical to the proposal,
// or nil when no duplicate is found. The threshold comes from the R-03 governance
// config (dedup_threshold).
func (s *Service) findNearDuplicate(ctx context.Context, projectID, domainName, aclID, summary string, vec []float64, claimKey, claimValue string, excludeIDs ...string) (*domain.Knowledge, error) {
	gcfg, err := s.LoadGovernanceConfig(ctx)
	if err != nil {
		gcfg = DefaultGovernanceConfig()
	}
	threshold := gcfg.DedupThreshold
	all, err := s.St.ListKnowledge(ctx, []string{aclID}, projectID, domainName, false)
	if err != nil {
		return nil, err
	}
	excluded := make(map[string]bool, len(excludeIDs))
	for _, id := range excludeIDs {
		excluded[id] = true
	}
	for i := range all {
		k := &all[i]
		if excluded[k.ID] {
			continue
		}
		// Structured claims with the same key but a conflicting value are not
		// duplicates: they must reach conflict detection so the contradiction is
		// recorded (and resolved) instead of being swallowed as a dedup hit.
		if strings.TrimSpace(claimKey) != "" {
			if hit, contradiction := claimsConflict(claimKey, claimValue, k.ClaimKey, k.ClaimValue); hit && contradiction {
				continue
			}
		}
		chunks, err := s.St.GetKnowledgeChunks(ctx, k.ID)
		if err != nil || len(chunks) == 0 {
			continue
		}
		ov := make([]float64, len(chunks[0].Embedding))
		for j, f := range chunks[0].Embedding {
			ov[j] = float64(f)
		}
		if len(ov) != len(vec) {
			continue
		}
		if search.CosineSimilarity(vec, ov) >= threshold {
			return k, nil
		}
	}
	return nil, nil
}

type TurnEventInput struct {
	SessionID        string   `json:"session_id"`
	TurnSeq          int      `json:"turn_seq"`
	ConclusionDigest string   `json:"conclusion_digest"`
	Content          string   `json:"content,omitempty"`
	ContentRef       string   `json:"content_ref,omitempty"`
	ProjectID        string   `json:"project_id,omitempty"`
	KnowledgeDomain  string   `json:"knowledge_domain,omitempty"`
	PostID           string   `json:"post_id,omitempty"`
	ToolCallSummary  string   `json:"tool_call_summary,omitempty"`
	ArtifactRefs     []string `json:"artifact_refs,omitempty"`
	IdempotencyKey   string   `json:"idempotency_key,omitempty"`
}

type TurnEventResult struct {
	EventID   string `json:"event_id"`
	Status    string `json:"status"`
	Duplicate bool   `json:"duplicate"`
}

func (s *Service) SubmitTurnConclusion(ctx context.Context, in TurnEventInput, apiKeyID, aclPolicyID string) (TurnEventResult, error) {
	in.SessionID = strings.TrimSpace(in.SessionID)
	in.ConclusionDigest = strings.TrimSpace(in.ConclusionDigest)
	aclPolicyID = strings.TrimSpace(aclPolicyID)
	if in.SessionID == "" {
		return TurnEventResult{}, errors.New("session_id is required")
	}
	if in.TurnSeq <= 0 {
		return TurnEventResult{}, errors.New("turn_seq must be > 0")
	}
	if in.ConclusionDigest == "" {
		return TurnEventResult{}, errors.New("conclusion_digest is required")
	}
	if strings.TrimSpace(in.Content) == "" && strings.TrimSpace(in.ContentRef) == "" {
		return TurnEventResult{}, errors.New("content or content_ref is required")
	}
	if aclPolicyID == "" {
		return TurnEventResult{}, errors.New("acl_policy_id is required")
	}
	if in.ProjectID == "" {
		in.ProjectID = "general"
	}
	if in.KnowledgeDomain == "" {
		in.KnowledgeDomain = "general"
	}
	now := domain.Now()
	tc := domain.TurnConclusion{ID: domain.NewID("turn"), SessionID: in.SessionID, TurnSeq: in.TurnSeq, ConclusionDigest: in.ConclusionDigest, Content: in.Content, ContentRef: in.ContentRef, ContentHash: sha256Hex([]byte(strings.Join([]string{in.ConclusionDigest, in.Content, in.ContentRef}, "\x00"))), ProjectID: in.ProjectID, KnowledgeDomain: in.KnowledgeDomain, PostID: in.PostID, ACLPolicyID: aclPolicyID, ToolCallSummary: in.ToolCallSummary, ArtifactRefs: in.ArtifactRefs, Status: "submitted", CreatedAt: now}
	existing, created, err := s.St.InsertTurnConclusionIfAbsent(ctx, tc)
	if err != nil {
		if errors.Is(err, store.ErrSessionACLConflict) {
			return TurnEventResult{}, fmt.Errorf("session_id %q is already owned by another ACL policy; cross-ACL session reuse is not allowed: %w", in.SessionID, err)
		}
		if errors.Is(err, store.ErrConflict) {
			return TurnEventResult{}, fmt.Errorf("session_id + turn_seq already exists with different content: %w", err)
		}
		return TurnEventResult{}, err
	}
	if !created {
		return TurnEventResult{EventID: existing.ID, Status: "queued", Duplicate: true}, nil
	}
	task := domain.DistillationTask{ID: domain.NewID("distill"), SessionID: in.SessionID, TurnSeq: in.TurnSeq, APIKeyID: apiKeyID, ACLPolicyID: aclPolicyID, Status: "pending", CreatedAt: now, UpdatedAt: now}
	if err := s.St.InsertDistillationTask(ctx, task); err != nil {
		return TurnEventResult{}, err
	}
	_ = s.audit(ctx, "key:"+apiKeyID, "turn_concluded", "turn_conclusion", existing.ID, aclPolicyID, "allow", fmt.Sprintf("session=%s turn=%d", in.SessionID, in.TurnSeq))
	if err := s.enqueue(ctx, "distillation", "sched", DistillTaskPayload{TaskID: task.ID}); err != nil {
		return TurnEventResult{}, err
	}
	if s.Sched == nil {
		go func(tid string) { _ = s.ProcessDistillationTask(context.Background(), tid) }(task.ID)
	}
	return TurnEventResult{EventID: existing.ID, Status: "queued"}, nil
}

type QualityDecision struct {
	Passed  bool
	Reasons []string
}

var secretLike = regexp.MustCompile(`(?i)(api[_-]?key|access[_-]?token|secret|password|passwd|authorization)\s*[:=]\s*[^\s]{8,}`)
var highRiskTopics = regexp.MustCompile(`(?i)(合同|报价|quotation|价格|pricing|金额|amount|预算|budget|财务|financial|付款|payment|安全漏洞|security vulnerability|cve-|个人信息|personal data|pii|身份证|手机号|bank account)`)

// EvaluateQualityGate is the M1 automatic quality gate. It is intentionally
// conservative: anything uncertain stays provisional and is not auto-published.
func EvaluateQualityGate(k domain.Knowledge, ev []domain.Evidence, threshold float64) QualityDecision {
	d := QualityDecision{Passed: true}
	add := func(format string, args ...any) {
		d.Passed = false
		d.Reasons = append(d.Reasons, fmt.Sprintf(format, args...))
	}
	if strings.TrimSpace(k.Title) == "" {
		add("title is required")
	}
	if strings.TrimSpace(k.Summary) == "" {
		add("summary is required")
	}
	if k.ProjectID == "" {
		add("project_id is required")
	}
	if k.KnowledgeDomain == "" {
		add("knowledge_domain is required")
	}
	if k.ACLPolicyID == "" {
		add("acl_policy_id is required")
	}
	if strings.TrimSpace(k.Owner) == "" {
		add("owner is required")
	}
	if len(ev) == 0 {
		add("evidence is required")
	}
	for _, e := range ev {
		if strings.TrimSpace(e.RefPath) == "" && strings.TrimSpace(e.Quote) == "" {
			add("evidence must have a reference or quote")
			break
		}
	}
	// Evidence authenticity is an independent gate from the self-reported
	// confidence: at least one verified_* item (chunk/source/digest) must back
	// the candidate, any mismatch blocks auto-publication, and self-attested
	// external references or legacy unverified rows never pass on their own.
	verifiedCount := 0
	for _, e := range ev {
		v := strings.TrimSpace(e.Verification)
		switch {
		case v == VerificationMismatch:
			add("evidence %s failed verification (mismatch)", evidenceLabel(e))
		case IsVerifiedEvidence(v):
			verifiedCount++
		case v == VerificationSelfAttested:
			// Supplemental only; cannot satisfy the verified_* requirement.
		default:
			add("evidence %s has no verification status", evidenceLabel(e))
		}
	}
	if len(ev) > 0 && verifiedCount == 0 {
		add("at least one verified evidence is required; self-attested or unverified evidence cannot auto-publish")
	}
	if k.Confidence < threshold {
		add("confidence %.3f is below threshold %.3f", k.Confidence, threshold)
	}
	if secretLike.MatchString(k.Title + "\n" + k.Summary) {
		add("possible secret/credential content must be human-reviewed")
	}
	if highRiskTopics.MatchString(k.Title + "\n" + k.Summary) {
		add("high-risk topic (contract/price/finance/security/PII) must be human-reviewed")
	}
	if k.ValidTo != nil {
		if t, err := time.Parse(time.RFC3339Nano, *k.ValidTo); err == nil && t.Before(time.Now().UTC()) {
			add("knowledge is expired")
		}
	}
	return d
}

func evidenceLabel(e domain.Evidence) string {
	if id := strings.TrimSpace(e.ID); id != "" {
		return id
	}
	if ref := strings.TrimSpace(e.RefPath); ref != "" {
		return ref
	}
	return "evidence"
}

type distillResult struct {
	Title              string  `json:"title"`
	Summary            string  `json:"summary"`
	Confidence         float64 `json:"confidence"`
	Reusable           bool    `json:"reusable"`
	ReusableConfidence float64 `json:"reusable_confidence"`
	Reason             string  `json:"reason,omitempty"`
}

const gapWaitSettingPrefix = "distill_gap_wait_"

// gapWaitStart returns when the current gap wait began for the session,
// persisting the first observation so the timeout survives soft retries and
// scheduler restarts. A missing or malformed marker starts the wait now.
func (s *Service) gapWaitStart(ctx context.Context, sessionID string, now time.Time) (time.Time, error) {
	key := gapWaitSettingPrefix + sessionID
	raw, ok, err := s.St.GetSetting(ctx, key)
	if err != nil {
		return time.Time{}, err
	}
	if ok && strings.TrimSpace(raw) != "" {
		if t, perr := time.Parse(time.RFC3339Nano, strings.TrimSpace(raw)); perr == nil {
			return t.UTC(), nil
		}
	}
	if err := s.St.SetSetting(ctx, key, now.UTC().Format(time.RFC3339Nano)); err != nil {
		return time.Time{}, err
	}
	return now.UTC(), nil
}

// clearGapWaitStart removes any gap-wait marker for the session. It is called
// when the gap is filled, when the wait times out, or when the task becomes
// late, so a future gap starts a fresh timeout window.
func (s *Service) clearGapWaitStart(ctx context.Context, sessionID string) {
	key := gapWaitSettingPrefix + sessionID
	if raw, ok, err := s.St.GetSetting(ctx, key); err == nil && ok && raw != "" {
		_ = s.St.SetSetting(ctx, key, "")
	}
}

// missingTurnSeqs returns the turn_seq values in [fromSeq, toSeq] that have no
// recorded turn conclusion for the session.
func (s *Service) missingTurnSeqs(ctx context.Context, sessionID string, fromSeq, toSeq int) ([]int, error) {
	if fromSeq > toSeq {
		return nil, nil
	}
	turns, err := s.St.ListTurnConclusionsBySessionRange(ctx, sessionID, fromSeq, toSeq)
	if err != nil {
		return nil, err
	}
	seen := make(map[int]bool, len(turns))
	for _, t := range turns {
		seen[t.TurnSeq] = true
	}
	var missing []int
	for seq := fromSeq; seq <= toSeq; seq++ {
		if !seen[seq] {
			missing = append(missing, seq)
		}
	}
	return missing, nil
}

// distillWithLLM asks the configured LLM to turn one turn's conclusion into a
// compact, publishable knowledge entry. Any failure is reported to the caller,
// which then falls back to the deterministic extraction.
func (s *Service) distillWithLLM(ctx context.Context, digest, content string) (distillResult, llm.Usage, error) {
	system := "You distill an agent turn conclusion into one factual shared-memory entry. First judge whether the turn contains a reusable, generalizable conclusion (a fact, decision, convention, pitfall, checklist, or SOP) versus transient process narration, one-off task status, or chat filler. Respond with JSON only: {\"reusable\": bool, \"reusable_confidence\": number 0..1, \"reason\": string, \"title\": string, \"summary\": string, \"confidence\": number 0..1}. If not reusable set reusable=false, title=\"\" and summary=\"\". Never include credentials, secrets, or raw personal data."
	user := "turn_digest: " + digest + "\ncontent: " + truncateRunes(content, 8000)
	out, usage, err := s.completeLLM(ctx, llmCallMetaFor(ctx, llmPurposeDistill, "", ""), system, user)
	if err != nil {
		return distillResult{}, usage, err
	}
	out = strings.TrimSpace(out)
	if i := strings.Index(out, "{"); i >= 0 {
		out = out[i:]
	}
	if i := strings.LastIndex(out, "}"); i >= 0 {
		out = out[:i+1]
	}
	var r distillResult
	if err := json.Unmarshal([]byte(out), &r); err != nil {
		return distillResult{}, usage, err
	}
	r.Title = strings.TrimSpace(r.Title)
	r.Summary = strings.TrimSpace(r.Summary)
	if r.Confidence <= 0 || r.Confidence > 1 {
		r.Confidence = 0.7
	}
	return r, usage, nil
}

// singleLineError flattens an error into one bounded log line. Provider error
// bodies can contain newlines, terminal control characters or large payloads;
// keep operational logs readable and avoid dumping an unbounded response into
// the log stream.
func singleLineError(err error, maxRunes int) string {
	if err == nil {
		return ""
	}
	cleaned := strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, err.Error())
	return truncateRunes(strings.Join(strings.Fields(cleaned), " "), maxRunes)
}

// writeWiki writes one LLM-Wiki commit for a knowledge node without enqueueing a
// change event (used by the maintenance loop to avoid self-perpetuating changes).
func (s *Service) writeWiki(ctx context.Context, k domain.Knowledge) error {
	if s.Wiki == nil {
		return nil
	}
	md := "# " + k.Title + "\n\n" + k.Summary + "\n"
	meta := map[string]string{"knowledge_id": k.ID, "project_id": k.ProjectID, "knowledge_domain": k.KnowledgeDomain, "version": fmt.Sprint(k.Version), "confidence": fmt.Sprintf("%.3f", k.Confidence), "status": k.Status, "created_at": k.CreatedAt}
	hash, err := s.Wiki.Write(k.NodeID, md, meta)
	if err != nil {
		return err
	}
	return s.audit(ctx, "system", "wiki_publish", "knowledge", k.ID, k.ACLPolicyID, "allow", "commit="+hash)
}

// publishWiki records a published knowledge node as one LLM-Wiki commit and enqueues
// a wiki change event for downstream maintenance.
func (s *Service) publishWiki(ctx context.Context, k domain.Knowledge) error {
	if err := s.writeWiki(ctx, k); err != nil {
		return err
	}
	_ = s.RecordWikiChange(ctx, k.ID, "update", k.ProjectID, k.KnowledgeDomain)
	return nil
}

func withinMergeWindow(anchor, ts string, window time.Duration) bool {
	if window <= 0 {
		return true
	}
	a, err1 := time.Parse(time.RFC3339Nano, anchor)
	t, err2 := time.Parse(time.RFC3339Nano, ts)
	if err1 != nil || err2 != nil {
		return false
	}
	d := t.Sub(a)
	if d < 0 {
		d = -d
	}
	return d <= window
}

// validateTaskACL requires the distillation task's recorded ACL owner to match
// the API key that is executing it. Empty ACLs (legacy/unresolved tasks, keys
// without a policy) are rejected fail-closed rather than treated as a match.
func validateTaskACL(task domain.DistillationTask, key domain.APIKey) error {
	if task.ACLPolicyID == "" {
		return fmt.Errorf("%w: distillation task %s for session %q has no recorded ACL owner; refusing to process under api key %s", store.ErrSessionACLConflict, task.ID, task.SessionID, key.ID)
	}
	if key.ACLPolicyID == "" {
		return fmt.Errorf("%w: api key %s has no ACL policy; refusing to process distillation task %s", store.ErrSessionACLConflict, key.ID, task.ID)
	}
	if task.ACLPolicyID != key.ACLPolicyID {
		return fmt.Errorf("%w: distillation task %s belongs to ACL %q but api key %s belongs to ACL %q; refusing cross-ACL distillation of session %q", store.ErrSessionACLConflict, task.ID, task.ACLPolicyID, key.ID, key.ACLPolicyID, task.SessionID)
	}
	return nil
}

// validateTurnACL requires the target turn conclusion to be owned by the same
// ACL as the API key executing the distillation task. Legacy rows with an
// unresolved ACL never match.
func validateTurnACL(tc domain.TurnConclusion, key domain.APIKey) error {
	if tc.ACLPolicyID == "" {
		return fmt.Errorf("%w: turn conclusion session=%q turn=%d has no recorded ACL owner (legacy or unowned); refusing to distill under ACL %q", store.ErrSessionACLConflict, tc.SessionID, tc.TurnSeq, key.ACLPolicyID)
	}
	if tc.ACLPolicyID != key.ACLPolicyID {
		return fmt.Errorf("%w: turn conclusion session=%q turn=%d belongs to ACL %q but api key %s belongs to ACL %q; refusing cross-ACL distillation", store.ErrSessionACLConflict, tc.SessionID, tc.TurnSeq, tc.ACLPolicyID, key.ID, key.ACLPolicyID)
	}
	return nil
}

// rejectDistillationTaskACL terminally fails a task that violates session ACL
// ownership without touching the turn conclusion (which may belong to another
// ACL or be an unowned legacy row) and without creating knowledge.
func (s *Service) rejectDistillationTaskACL(ctx context.Context, task domain.DistillationTask, cause error) error {
	task.Status = "failed"
	task.ErrorMessage = truncateRunes(cause.Error(), 2000)
	task.UpdatedAt = domain.Now()
	_ = s.St.UpdateDistillationTask(ctx, task)
	_ = s.audit(ctx, "system", "distill_acl_conflict", "distillation_task", task.ID, task.ACLPolicyID, "deny", cause.Error())
	return scheduler.LimitAttempts(cause, max(task.Attempt, 1))
}

func (s *Service) ProcessDistillationTask(ctx context.Context, taskID string) error {
	task, err := s.St.GetDistillationTask(ctx, taskID)
	if err != nil {
		return err
	}
	// OpenCode Go routes chat traffic by a stable conversation id; use the SEAN
	// session so each distillation conversation keeps one x-opencode-session value.
	if task.SessionID != "" {
		ctx = llm.WithSession(ctx, "sean-"+task.SessionID)
	}
	if task.Status == "done" {
		return nil
	}
	dcc, dccErr := s.LoadDistillConsistencyConfig(ctx)
	if dccErr != nil {
		dcc = DefaultDistillConsistencyConfig()
	}
	defaults := DefaultDistillConsistencyConfig()
	if dcc.SessionLeaseMinutes <= 0 {
		dcc.SessionLeaseMinutes = defaults.SessionLeaseMinutes
	}
	if dcc.DistillMaxRetries < 0 {
		dcc.DistillMaxRetries = defaults.DistillMaxRetries
	}
	claimed, err := s.St.ClaimDistillationTask(ctx, taskID, dcc.SessionLeaseMinutes, dcc.DistillMaxRetries)
	if err != nil {
		return err
	}
	if !claimed {
		return s.handleUnclaimedDistillationTask(ctx, taskID, dcc)
	}
	// Refresh the task so Attempt carries the increment performed by the atomic
	// claim; fall back to the pre-claim value plus one if the refresh fails.
	if latest, gerr := s.St.GetDistillationTask(ctx, taskID); gerr == nil {
		task = latest
	} else {
		task.Attempt++
	}
	maxAttempts := 1 + dcc.DistillMaxRetries
	// partialKnowledgeID is set once SaveKnowledgeBundle succeeds so a final
	// attempt that fails during post-save finalization can hand the partial row
	// to explicit human review instead of leaving an unticketed provisional item.
	partialKnowledgeID := ""
	// Distillation enforces its own attempt budget (1 + distill_max_retries).
	// Advertise it on every retryable error so the scheduler honors it even when
	// its global MaxAttempts is lower.
	budget := func(cause error) error {
		return scheduler.LimitAttempts(cause, maxAttempts)
	}
	fail := func(cause error) error {
		if task.Attempt >= maxAttempts && partialKnowledgeID != "" {
			s.holdPartialDistillationForReview(ctx, task, partialKnowledgeID, cause)
		}
		return budget(s.failDistill(ctx, task, cause))
	}
	task.Status = "running"
	task.ErrorMessage = ""
	task.UpdatedAt = domain.Now()
	// Resolve the API key and validate the task's ACL before reading or mutating
	// any session data. A task may only process turns owned by its own ACL.
	key, err := s.St.GetAPIKey(ctx, task.APIKeyID)
	if err != nil {
		return fail(err)
	}
	if err := validateTaskACL(task, key); err != nil {
		return s.rejectDistillationTaskACL(ctx, task, err)
	}
	tc, err := s.St.GetTurnConclusionBySessionSeq(ctx, task.SessionID, task.TurnSeq)
	if err != nil {
		return fail(err)
	}
	if err := validateTurnACL(tc, key); err != nil {
		return s.rejectDistillationTaskACL(ctx, task, err)
	}
	gapPolicy := dcc.GapPolicy
	// session_state remains keyed by session_id only: fail-closed ownership
	// means a session's watermark can only be advanced by tasks of its owning
	// ACL (task/key/turn ACLs were validated above). Legacy mixed-ACL rows can
	// at worst cause a conservative late-turn skip, never a cross-ACL merge.
	state, stateOK, err := s.St.GetSessionState(ctx, task.SessionID)
	if err != nil {
		return fail(err)
	}
	watermark := 0
	if stateOK {
		watermark = state.LastDistilledTurn
	}
	if stateOK && task.TurnSeq <= watermark {
		_ = s.audit(ctx, "system", "late_turn_ignored", "turn_conclusion", task.SessionID, "", "allow", fmt.Sprintf("turn_seq=%d <= watermark=%d", task.TurnSeq, watermark))
		if gapPolicy == "wait" {
			s.clearGapWaitStart(ctx, task.SessionID)
		}
		task.Status = "done"
		task.UpdatedAt = domain.Now()
		_ = s.St.UpdateDistillationTask(ctx, task)
		return nil
	}
	// R-09: gap_policy=wait defers processing while any turn in
	// [watermark+1, maxSeq] is still missing. The deferral is a soft retry: the
	// claim is released so neither the task attempt nor the scheduler job attempt
	// is consumed, the watermark is not advanced, and the per-session lease is
	// acquired only after the gap is filled or the wait times out. The wait
	// start is persisted so the timeout survives retries/restarts.
	if gapPolicy == "wait" {
		waitThrough := task.TurnSeq
		if maxSeq, merr := s.St.MaxTurnConclusionSeq(ctx, task.SessionID); merr != nil {
			return fail(merr)
		} else if maxSeq > waitThrough {
			waitThrough = maxSeq
		}
		missing, merr := s.missingTurnSeqs(ctx, task.SessionID, watermark+1, waitThrough)
		if merr != nil {
			return fail(merr)
		}
		if len(missing) == 0 {
			s.clearGapWaitStart(ctx, task.SessionID)
		} else {
			timeout := time.Duration(dcc.GapWaitTimeoutSec) * time.Second
			started, serr := s.gapWaitStart(ctx, task.SessionID, time.Now().UTC())
			if serr != nil {
				return fail(fmt.Errorf("record gap wait start for session %s: %w", task.SessionID, serr))
			}
			if elapsed := time.Since(started); elapsed < timeout {
				released, rerr := s.St.ReleaseDistillationClaim(ctx, task.ID, task.Attempt)
				if rerr != nil {
					return scheduler.SoftRetry(0, fmt.Errorf("turn sequence gap for session %s missing turn_seq=%v (release claim: %w)", task.SessionID, missing, rerr))
				}
				if !released {
					return scheduler.SoftRetry(0, fmt.Errorf("turn sequence gap for session %s missing turn_seq=%v (claim changed before release)", task.SessionID, missing))
				}
				return scheduler.SoftRetry(0, fmt.Errorf("turn sequence gap for session %s missing turn_seq=%v; waiting up to %s for gap_policy=wait", task.SessionID, missing, timeout))
			}
			// Wait timed out: clear the marker and continue with the normal skip
			// path, which audits the missing boundaries as turn_seq_gap below.
			s.clearGapWaitStart(ctx, task.SessionID)
			_ = s.audit(ctx, "system", "turn_seq_gap_wait_timeout", "turn_conclusion", task.SessionID, "", "allow", fmt.Sprintf("missing turn_seq=%v after waiting %s (gap_policy=wait)", missing, timeout))
		}
	}
	// R-09: per-session lease serializes distillation for the same session.
	if !s.sessLease.acquire(task.SessionID, time.Duration(dcc.SessionLeaseMinutes)*time.Minute) {
		_ = s.audit(ctx, "system", "session_lock_wait", "session_state", task.SessionID, "", "allow", "another distillation task holds the session lease")
		// A busy session lease is a transient condition, not a distillation
		// failure. Release the claim back to pending and roll back this
		// attempt, then ask the scheduler for a soft retry so waiting for the
		// lease never consumes the job's attempt budget or fails the job.
		released, rerr := s.St.ReleaseDistillationClaim(ctx, task.ID, task.Attempt)
		if rerr != nil {
			return scheduler.SoftRetry(0, fmt.Errorf("session lease busy for %s (release claim: %w)", task.SessionID, rerr))
		}
		if !released {
			return scheduler.SoftRetry(0, fmt.Errorf("session lease busy for %s (claim changed before release)", task.SessionID))
		}
		return scheduler.SoftRetry(0, fmt.Errorf("session lease busy for %s; task requeued", task.SessionID))
	}
	defer s.sessLease.release(task.SessionID)
	window := time.Duration(s.MVP.MergeWindowSec) * time.Second
	turns := []domain.TurnConclusion{tc}
	if window > 0 {
		from := 1
		if state, ok, err := s.St.GetSessionState(ctx, task.SessionID); err == nil && ok {
			from = state.LastDistilledTurn + 1
		}
		if maxSeq, err := s.St.MaxTurnConclusionSeq(ctx, task.SessionID); err != nil {
			return fail(err)
		} else if maxSeq >= from {
			cands, err := s.St.ListTurnConclusionsBySessionRange(ctx, task.SessionID, from, maxSeq)
			if err != nil {
				return fail(err)
			}
			var merged []domain.TurnConclusion
			for _, t := range cands {
				// Fail closed: only turns owned by the same ACL may be merged
				// into this knowledge item. Legacy rows with an unresolved ('')
				// ACL or rows from another ACL are never included.
				if t.ACLPolicyID == "" || t.ACLPolicyID != key.ACLPolicyID {
					continue
				}
				if withinMergeWindow(tc.CreatedAt, t.CreatedAt, window) {
					merged = append(merged, t)
				}
			}
			if len(merged) > 0 {
				turns = merged
			}
		}
	}
	var contents, digests []string
	for _, t := range turns {
		c := strings.TrimSpace(t.Content)
		if c == "" {
			c = strings.TrimSpace(t.ConclusionDigest)
		}
		if c != "" {
			contents = append(contents, c)
		}
		if strings.TrimSpace(t.ConclusionDigest) != "" {
			digests = append(digests, strings.TrimSpace(t.ConclusionDigest))
		}
	}
	content := strings.Join(contents, "\n\n")
	digest := strings.Join(digests, " / ")
	if content == "" {
		return fail(errors.New("turn conclusion has no content to distill"))
	}
	lastSeq := turns[len(turns)-1].TurnSeq
	firstSeq := turns[0].TurnSeq
	// R-09: audit boundary turn_seq gaps (from watermark+1 through lastSeq).
	seenSeq := map[int]bool{}
	for _, t := range turns {
		seenSeq[t.TurnSeq] = true
	}
	for seq := watermark + 1; seq <= lastSeq; seq++ {
		if !seenSeq[seq] {
			_ = s.audit(ctx, "system", "turn_seq_gap", "turn_conclusion", task.SessionID, "", "allow", fmt.Sprintf("missing turn_seq=%d (gap_policy=%s)", seq, gapPolicy))
		}
	}
	now := domain.Now()
	distillActor := "key:" + task.APIKeyID
	// Deterministic id so a task retry recovers the same knowledge row and never
	// inserts a second one after a crash or a post-save finalization failure.
	kID := "k" + sha256Hex([]byte(fmt.Sprintf("%s|%d|%d|%s", task.SessionID, firstSeq, lastSeq, digest)))[:20]
	if existing, err := s.St.GetKnowledge(ctx, kID); err == nil {
		if existing.ACLPolicyID != key.ACLPolicyID {
			// Never reset or overwrite knowledge owned by another ACL, even if a
			// legacy/direct cross-ACL row would collide on the deterministic id.
			return s.rejectDistillationTaskACL(ctx, task, fmt.Errorf("%w: deterministic knowledge %s for session %q already exists under ACL %q; refusing to process session %q under ACL %q", store.ErrSessionACLConflict, existing.ID, task.SessionID, existing.ACLPolicyID, task.SessionID, key.ACLPolicyID))
		}
		// A previous attempt saved the deterministic knowledge row but did not
		// finish finalization (for example its index/wiki step failed, or the
		// process exited before turns/watermark/ticket were committed). Marking
		// the task done here would leave that partial state behind. Remove the
		// partial row and all of its derived rows (search index, chunks,
		// evidence, versions, activation links and decision tickets), then run
		// the normal pipeline again. The deterministic ID keeps the row unique.
		if s.Search != nil {
			if derr := s.Search.DeleteKnowledge(ctx, []string{existing.ID}); derr != nil {
				return fail(fmt.Errorf("reset partial knowledge %s search rows: %w", existing.ID, derr))
			}
		}
		if derr := s.St.DeleteKnowledgeByID(ctx, existing.ID); derr != nil {
			return fail(fmt.Errorf("reset partial knowledge %s: %w", existing.ID, derr))
		}
		_ = s.audit(ctx, "system", "distill_retry_reset", "knowledge", existing.ID, existing.ACLPolicyID, "allow", fmt.Sprintf("task=%s attempt=%d turns=%d..%d", task.ID, task.Attempt, firstSeq, lastSeq))
	}
	title := truncateRunes(strings.ReplaceAll(strings.TrimSpace(digest), "\n", " "), 200)
	if title == "" {
		title = "会话结论"
	}
	summary := truncateRunes(content, 4000)
	confidence := max(s.MVP.ConfidencePublish, 0.7)
	// Budget scope comes from the turn conclusion's project/domain (the
	// distillation input scope); taxonomy replan below may move the final
	// knowledge row, but the LLM call is charged to the submitted scope.
	projectID := tc.ProjectID
	if projectID == "" {
		projectID = "general"
	}
	knDomain := tc.KnowledgeDomain
	if knDomain == "" {
		knDomain = "general"
	}
	// Unified LLM budget metadata: provider attempts in this task are charged to
	// the submitted scope, and Attempt > 1 marks them as retries. Nested
	// taxonomy/conflict calls inherit the attempt while using their own scope.
	ctx = withLLMCallMeta(ctx, llmCallMeta{ProjectID: projectID, KnowledgeDomain: knDomain, Attempt: task.Attempt})
	// Knowledge-QC reusability gate (Owner 2026-12-23). Only a reusable turn may
	// auto-publish. Non-reusable turns are discarded; unverifiable turns (no LLM,
	// call failure, exhausted budget, or low reusability confidence) stay
	// provisional for human review with a cause-specific ticket reason. Provider
	// call failures are logged; raw provider responses never enter the ticket.
	reusable := false
	reusableReason := ""
	// completeLLM enforces token/call/distill budgets and the opt-in cache; an
	// exhausted budget simply falls through to the deterministic fallback below.
	if s.LLM == nil {
		reusableReason = "reusability unverified (LLM not configured; deterministic fallback); held for review"
	} else {
		r, _, err := s.distillWithLLM(ctx, digest, content)
		if err != nil {
			if errors.Is(err, ErrLLMBudgetExhausted) {
				reusableReason = "reusability unverified (LLM daily budget exhausted; deterministic fallback); held for review"
			} else {
				reusableReason = "reusability unverified (LLM call failed; deterministic fallback; details in server logs); held for review"
				log.Printf("sean: distill LLM call failed (task=%q session=%q turns=%d..%d): %s", task.ID, task.SessionID, firstSeq, lastSeq, singleLineError(err, 500))
			}
		} else {
			if r.Reusable && r.Title != "" && r.Summary != "" {
				title = truncateRunes(r.Title, 200)
				summary = truncateRunes(r.Summary, 4000)
				confidence = r.Confidence
				reusable = r.ReusableConfidence >= s.MVP.ReusableMinConfidence
				if !reusable {
					reusableReason = fmt.Sprintf("reusable_confidence %.3f is below threshold %.3f; held for review", r.ReusableConfidence, s.MVP.ReusableMinConfidence)
				}
				// Tokens were already charged per attempt by completeLLM; count
				// only successful reusable distillations here.
				s.consumeDailyDistillCount(ctx, projectID, knDomain)
			} else {
				return s.discardDistill(ctx, task, turns, firstSeq, lastSeq, r.Reason)
			}
		}
	}
	// Taxonomy Replan: when LLM-assisted distillation is available and enabled, the
	// LLM re-plans the project/knowledge_domain from the distilled title/summary.
	var classifyRec *domain.KnowledgeClassification
	if tcfg, err := s.LoadTaxonomyReplanConfig(ctx); err == nil && tcfg.LLMTaxonomyReplanEnabled && s.LLM != nil {
		projects, domains, serr := s.taxonomySnapshot(ctx)
		if serr == nil {
			rel := s.computeTaxonomyRelatedness(ctx, tcfg, s.Embedder.Embed(summary), key.ACLPolicyID, knDomain)
			if r, cerr := s.classifyTaxonomy(ctx, title, summary, projectID, knDomain, projects, domains, rel); cerr == nil && r.Confidence >= tcfg.MinConfidence {
				p := strings.TrimSpace(r.ProjectID)
				d := strings.TrimSpace(r.KnowledgeDomain)
				if p == "" {
					p = projectID
				} else if !containsStr(projects, p) && !r.IsNewProject && !tcfg.AllowNewProject {
					p = projectID
				}
				if d == "" {
					d = knDomain
				} else if !containsStr(domains, d) && !r.IsNewKnowledgeDomain && !tcfg.AllowNewKnowledgeDomain {
					d = knDomain
				}
				projectID, knDomain = p, d
				rec := domain.KnowledgeClassification{ID: domain.NewID("kcx"), KnowledgeID: kID, ProjectID: projectID, KnowledgeDomain: knDomain, Source: "llm", Confidence: r.Confidence, Reason: withRelatednessAnnotation(r.Reason, rel), ChangedBy: "system:distill", CreatedAt: now}
				classifyRec = &rec
			}
		}
	}
	owner := strings.TrimSpace(key.Owner)
	if owner == "" {
		owner = "key:" + task.APIKeyID
	}
	// Knowledge-QC: auto-distilled (hybrid) knowledge gets a default validity window.
	var validToPtr *string
	if s.MVP.HybridDefaultValidDays > 0 {
		vt := time.Now().UTC().Add(time.Duration(s.MVP.HybridDefaultValidDays) * 24 * time.Hour).Format(time.RFC3339Nano)
		validToPtr = &vt
	}
	k := domain.Knowledge{ID: kID, NodeID: kID, Title: title, Summary: summary, ProjectID: projectID, KnowledgeDomain: knDomain, PostID: tc.PostID, ACLPolicyID: key.ACLPolicyID, Status: "provisional", Confidence: confidence, SourceType: "hybrid", Version: 1, Owner: owner, SourceSessionID: tc.SessionID, ValidTo: validToPtr, ConflictState: "none", CreatedAt: now, UpdatedAt: now}
	k.AuthorityLevel, k.AuthorityReason = s.evaluateAuthority(ctx, k)
	ref := fmt.Sprintf("session:%s#turn-%d", tc.SessionID, tc.TurnSeq)
	if len(turns) > 1 {
		ref = fmt.Sprintf("session:%s#turn-%d..%d", tc.SessionID, turns[0].TurnSeq, turns[len(turns)-1].TurnSeq)
	}
	// The quote is the full conclusion digest (never a truncated digest) so the
	// evidence chain can be re-verified against turn_conclusion even after the
	// long-lived raw content is cleared.
	ev := domain.Evidence{ID: domain.NewID("ev"), KnowledgeID: kID, EvidenceType: "chat", RefPath: ref, Quote: digest}
	ev, verr := s.VerifyEvidenceChain(ctx, ev, key.ACLPolicyID)
	if verr != nil {
		return fail(verr)
	}
	vec64 := s.Embedder.Embed(k.Summary)
	if len(vec64) == 0 {
		return fail(errors.New("embedding returned an empty vector"))
	}
	// R-03: semantic dedup on the distillation path (same scope, cosine threshold).
	if dup, err := s.findNearDuplicate(ctx, projectID, knDomain, key.ACLPolicyID, k.Summary, vec64, "", ""); err == nil && dup != nil {
		s.recordSessionBreakerOutcome(ctx, task.SessionID, breakerEventDuplicate, distillActor, fmt.Sprintf("task=%s duplicate_of=%s turns=%d..%d", task.ID, dup.ID, firstSeq, lastSeq))
		_ = s.St.SetSessionState(ctx, task.SessionID, lastSeq)
		task.Status = "done"
		task.UpdatedAt = domain.Now()
		_ = s.St.UpdateDistillationTask(ctx, task)
		_ = s.audit(ctx, "system", "distill_duplicate", "distillation_task", task.ID, "", "allow", fmt.Sprintf("duplicate of %s turns=%d..%d", dup.ID, firstSeq, lastSeq))
		return nil
	}
	vec := make([]float32, len(vec64))
	for i := range vec64 {
		vec[i] = float32(vec64[i])
	}
	ch := domain.KnowledgeChunk{ID: domain.NewID("chunk"), KnowledgeID: kID, ChunkIndex: 0, Content: k.Summary, ContentHash: sha256Hex([]byte(k.Summary)), Embedding: vec, ACLPolicyID: k.ACLPolicyID}
	decision := EvaluateQualityGate(k, []domain.Evidence{ev}, s.MVP.ConfidencePublish)
	if !reusable {
		decision.Passed = false
		decision.Reasons = append(decision.Reasons, reusableReason)
	}
	if decision.Passed && !s.gate.allow() {
		decision.Passed = false
		decision.Reasons = append(decision.Reasons, "auto-publish circuit breaker is open")
	}
	if decision.Passed && !s.MVP.AutoPublishEnabled {
		decision.Passed = false
		decision.Reasons = append(decision.Reasons, "auto-publish disabled by admin")
	}
	// R-08 same-session auto-publish breaker: while the session's breaker is
	// open, a candidate that would otherwise auto-publish (active/observed) is
	// held provisional with a review ticket and audit and never indexed or
	// published. Held candidates short-circuit before conflict detection; clean
	// candidates do not count toward (or reset) the rolling bad-event window.
	breakerHeld, breakerNote := s.autoPublishBreakerHold(ctx, task.SessionID, &decision)
	if decision.Passed {
		if s.MVP.ObservationHours > 0 {
			k.Status = "observed"
			due := time.Now().UTC().Add(time.Duration(s.MVP.ObservationHours) * time.Hour)
			dueS := due.Format(time.RFC3339Nano)
			k.ObservationUntil = &dueS
		} else {
			k.Status = "active"
		}
	}
	if err := s.St.SaveKnowledgeBundle(ctx, k, []domain.KnowledgeChunk{ch}, []domain.Evidence{ev}, "key:"+task.APIKeyID); err != nil {
		return fail(err)
	}
	partialKnowledgeID = k.ID
	// R-03 governance hard gate: automatic distillation must run conflict
	// detection before anything is indexed or published. The row exists now so
	// conflict detection can skip it while comparing against existing knowledge.
	// A rejected or unresolved candidate is intentionally held/rejected; the
	// turn is still marked distilled and the task/watermark advance below.
	if k.Status == "active" || k.Status == "observed" {
		openCount, rejected, cerr := s.DetectConflicts(ctx, k, vec64, distillActor)
		if cerr != nil {
			// A detection failure must never let uncertain knowledge publish.
			openCount = 1
			s.auditConflictDetectError(ctx, distillActor, k, cerr, "distillation conflict detection failed")
			s.recordSessionBreakerOutcome(ctx, task.SessionID, breakerEventDetectorError, distillActor, fmt.Sprintf("task=%s knowledge=%s error=%s", task.ID, k.ID, truncateRunes(cerr.Error(), 300)))
		}
		if rejected {
			_, _ = s.St.UpdateKnowledgeStatus(ctx, k.ID, "rejected")
			k.Status = "rejected"
			_ = s.audit(ctx, distillActor, "knowledge_conflict", "knowledge", k.ID, k.ACLPolicyID, "allow", "rejected by LLM conflict resolution")
			s.recordSessionBreakerOutcome(ctx, task.SessionID, breakerEventConflictRejected, distillActor, fmt.Sprintf("task=%s knowledge=%s", task.ID, k.ID))
		} else if openCount > 0 {
			_, _ = s.St.UpdateKnowledgeStatus(ctx, k.ID, "provisional")
			k.Status = "provisional"
			_ = s.audit(ctx, distillActor, "knowledge_conflict", "knowledge", k.ID, k.ACLPolicyID, "allow", fmt.Sprintf("open_conflicts=%d", openCount))
			s.recordSessionBreakerOutcome(ctx, task.SessionID, breakerEventOpenConflict, distillActor, fmt.Sprintf("task=%s knowledge=%s open_conflicts=%d", task.ID, k.ID, openCount))
		}
	}
	// Conflict auto-resolution may have merged content onto this candidate.
	// Reload the persisted row/chunk before indexing/publishing.
	publishChunks := []domain.KnowledgeChunk{ch}
	if k.Status == "active" {
		if fresh, gerr := s.St.GetKnowledge(ctx, k.ID); gerr == nil {
			k = fresh
		}
		if freshChunks, gerr := s.St.GetKnowledgeChunks(ctx, k.ID); gerr == nil && len(freshChunks) > 0 {
			publishChunks = freshChunks
		}
	}
	switch k.Status {
	case "active":
		if err := s.indexKnowledge(ctx, k, publishChunks); err != nil {
			s.rollbackPublish(ctx, k.ID)
			return fail(err)
		}
	case "provisional":
		if err := s.createReviewTicket(ctx, k, decision, distillActor); err != nil {
			return fail(err)
		}
		if breakerHeld {
			s.auditAutoPublishBreakerHold(ctx, distillActor, k.ID, k.ACLPolicyID, task.SessionID, breakerNote, fmt.Sprintf("task=%s", task.ID))
		}
	case "observed":
		// Held in the observation window; promoted later by PromoteObservations.
	case "rejected":
		// Auto-rejected by conflict resolution; never indexed, published or
		// ticketed for review.
	}
	if k.Status == "active" {
		_ = s.connectKnowledge(ctx, k, publishChunks)
		if err := s.publishWiki(ctx, k); err != nil {
			s.rollbackPublish(ctx, k.ID)
			return fail(err)
		}
		s.gate.record(true, s.MVP.CircuitBreakerPct)
	}
	if classifyRec != nil {
		_ = s.St.InsertKnowledgeClassification(ctx, *classifyRec)
	}
	for _, t := range turns {
		_ = s.St.SetTurnConclusionStatus(ctx, t.ID, "distilled")
		// R-05: keep the digest, drop the long-lived raw assistant text.
		_ = s.St.ClearTurnConclusionContent(ctx, t.ID)
	}
	task.Status = "done"
	task.UpdatedAt = domain.Now()
	if err := s.St.UpdateDistillationTask(ctx, task); err != nil {
		return budget(err)
	}
	if err := s.St.SetSessionState(ctx, task.SessionID, lastSeq); err != nil {
		return budget(err)
	}
	_ = s.audit(ctx, "system", "knowledge_distilled", "knowledge", k.ID, k.ACLPolicyID, "allow", fmt.Sprintf("task=%s status=%s turns=%d..%d", task.ID, k.Status, turns[0].TurnSeq, lastSeq))
	return nil
}

// handleUnclaimedDistillationTask resolves ClaimDistillationTask returning
// false. A fresh running task is owned by another worker (or was left running
// by a crashed process); ask the scheduler for a soft retry once its lease may
// have gone stale, without consuming the scheduler job attempt or the task
// attempt. A stale running task whose attempt budget is exhausted is made
// terminal so it cannot remain running forever.
func (s *Service) handleUnclaimedDistillationTask(ctx context.Context, taskID string, dcc DistillConsistencyConfig) error {
	latest, err := s.St.GetDistillationTask(ctx, taskID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return nil
		}
		return err
	}
	maxAttempts := 1 + dcc.DistillMaxRetries
	switch latest.Status {
	case "done":
		return nil
	case "pending", "failed":
		if latest.Attempt < maxAttempts {
			// The task was momentarily not claimable (for example a concurrent
			// claim transition). Retry softly without burning an attempt.
			return scheduler.SoftRetry(0, fmt.Errorf("distillation task %s is not claimable yet (status=%s attempt=%d); retrying", taskID, latest.Status, latest.Attempt))
		}
		// Failed/pending at the attempt cap is already terminal.
		return nil
	case "running":
		// Check the lease below.
	default:
		return nil
	}
	lease := time.Duration(dcc.SessionLeaseMinutes) * time.Minute
	if updated, perr := time.Parse(time.RFC3339Nano, latest.UpdatedAt); perr == nil {
		staleAt := updated.Add(lease)
		if now := time.Now().UTC(); now.Before(staleAt) {
			delay := staleAt.Sub(now) + time.Millisecond
			if delay < time.Millisecond {
				delay = time.Millisecond
			}
			return scheduler.SoftRetry(delay, fmt.Errorf("distillation task %s is still leased by another worker until %s", taskID, staleAt.Format(time.RFC3339Nano)))
		}
	}
	if latest.Attempt >= maxAttempts {
		cause := fmt.Errorf("distillation task %s lease expired at attempt %d/%d; retry budget exhausted", taskID, latest.Attempt, maxAttempts)
		_ = s.audit(ctx, "system", "distill_stale_exhausted", "distillation_task", taskID, "", "allow", cause.Error())
		_ = s.failDistill(ctx, latest, cause)
		return nil
	}
	// The lease is stale and the attempt budget still has room, but the atomic
	// claim did not win (a concurrent claim or clock skew). Try again softly.
	return scheduler.SoftRetry(0, fmt.Errorf("distillation task %s lease is stale but was not claimable; retrying", taskID))
}

// discardDistill marks a turn conclusion as non-reusable and advances the session
// watermark without creating knowledge. This implements the Knowledge-QC
// reusability gate: chat/process-only turns never enter the knowledge base.
func (s *Service) discardDistill(ctx context.Context, task domain.DistillationTask, turns []domain.TurnConclusion, firstSeq, lastSeq int, reason string) error {
	for _, tc := range turns {
		_ = s.St.SetTurnConclusionStatus(ctx, tc.ID, "discarded")
		_ = s.St.ClearTurnConclusionContent(ctx, tc.ID)
	}
	_ = s.St.SetSessionState(ctx, task.SessionID, lastSeq)
	task.Status = "done"
	task.UpdatedAt = domain.Now()
	_ = s.St.UpdateDistillationTask(ctx, task)
	_ = s.audit(ctx, "system", "distill_discarded", "distillation_task", task.ID, "", "allow", fmt.Sprintf("turns=%d..%d reason=%s", firstSeq, lastSeq, truncateRunes(reason, 200)))
	return nil
}

func (s *Service) failDistill(ctx context.Context, task domain.DistillationTask, cause error) error {
	task.Status = "failed"
	task.ErrorMessage = truncateRunes(cause.Error(), 2000)
	task.UpdatedAt = domain.Now()
	_ = s.St.UpdateDistillationTask(ctx, task)
	// Only reflect a failure onto a turn owned by the task's own ACL. A
	// mismatched/legacy task must never mutate another ACL's turn status.
	if task.ACLPolicyID != "" {
		if tc, err := s.St.GetTurnConclusionBySessionSeq(ctx, task.SessionID, task.TurnSeq); err == nil && tc.ACLPolicyID == task.ACLPolicyID {
			_ = s.St.SetTurnConclusionStatus(ctx, tc.ID, "failed")
		}
	}
	return cause
}

// holdPartialDistillationForReview keeps a knowledge row left behind by a
// post-save finalization failure on the last allowed attempt provisional and
// ensures it has an open review ticket, so an exhausted partial attempt is
// explicit human-review work instead of a silently stranded row.
func (s *Service) holdPartialDistillationForReview(ctx context.Context, task domain.DistillationTask, knowledgeID string, cause error) {
	k, err := s.St.GetKnowledge(ctx, knowledgeID)
	if err != nil {
		return
	}
	if k.Status != "provisional" {
		if _, uerr := s.St.UpdateKnowledgeStatus(ctx, knowledgeID, "provisional"); uerr != nil {
			return
		}
		k.Status = "provisional"
	}
	if open, err := s.St.ListDecisionTickets(ctx, "open", 200); err == nil {
		for _, t := range open {
			if t.KnowledgeID == knowledgeID {
				return
			}
		}
	}
	reason := truncateRunes("distillation finalization failed after retry budget exhausted: "+cause.Error(), 2000)
	t := domain.DecisionTicket{ID: domain.NewID("ticket"), KnowledgeID: knowledgeID, Kind: "quality_gate", Reason: reason, Status: "open", CreatedBy: "key:" + task.APIKeyID, CreatedAt: domain.Now()}
	if err := s.St.CreateDecisionTicket(ctx, t); err != nil {
		return
	}
	_ = s.audit(ctx, "system", "distill_partial_review", "knowledge", knowledgeID, k.ACLPolicyID, "allow", fmt.Sprintf("task=%s attempt=%d reason=%s", task.ID, task.Attempt, reason))
}

type ProposeInput struct {
	Title           string `json:"title"`
	Summary         string `json:"summary"`
	ProjectID       string `json:"project_id"`
	KnowledgeDomain string `json:"knowledge_domain"`
	PostID          string `json:"post_id,omitempty"`
	// Optional session id used for R-08 per-session auto-publish breaker
	// attribution (and stored as SourceSessionID for later promotion). MCP passes
	// it as a tool argument; HTTP accepts the body field or X-SEAN-Session-Id.
	SessionID      string            `json:"session_id,omitempty"`
	Confidence     float64           `json:"confidence,omitempty"` // self-reported; capped at MVP.ConfidencePublish
	SourceType     string            `json:"source_type"`
	Evidence       []ProposeEvidence `json:"evidence,omitempty"`
	IdempotencyKey string            `json:"idempotency_key,omitempty"`
	// R-03 structured fact: same non-empty claim_key with a different
	// normalized claim_value against existing knowledge is a rule contradiction.
	ClaimKey   string `json:"claim_key,omitempty"`
	ClaimValue string `json:"claim_value,omitempty"`
}

type ProposeEvidence struct {
	EvidenceType     string `json:"evidence_type"`
	RefPath          string `json:"ref_path"`
	Quote            string `json:"quote"`
	ChunkID          string `json:"chunk_id,omitempty"`
	SourceDocumentID string `json:"source_document_id,omitempty"`
	PageNo           int    `json:"page_no,omitempty"`
	ContentHash      string `json:"content_hash,omitempty"`
}

type ProposeResult struct {
	VersionID   string `json:"version_id"`
	KnowledgeID string `json:"knowledge_id"`
	Status      string `json:"status"`
	Next        string `json:"next"`
}

// ProposeKnowledge stores a caller-supplied knowledge candidate. Evidence is
// never fabricated: a proposal without caller-supplied evidence fails the
// quality gate and stays provisional for human review. Caller-supplied
// evidence is verified against stored chunks/source documents/turn digests at
// proposal time and the resulting verification metadata is persisted; only a
// verified_* chain can satisfy the evidence gate. Caller-supplied Confidence
// is treated as self-reported and is capped at the server's
// MVP.ConfidencePublish threshold, so it cannot self-promote a candidate past
// the gate; lower values are preserved.
func (s *Service) ProposeKnowledge(ctx context.Context, in ProposeInput, apiKeyID, aclPolicyID string) (ProposeResult, error) {
	in.Title = strings.TrimSpace(in.Title)
	in.Summary = strings.TrimSpace(in.Summary)
	in.SessionID = strings.TrimSpace(in.SessionID)
	in.ClaimKey = strings.TrimSpace(in.ClaimKey)
	in.ClaimValue = strings.TrimSpace(in.ClaimValue)
	proposeActor := "key:" + apiKeyID
	if in.Title == "" {
		return ProposeResult{}, errors.New("title is required")
	}
	if in.Summary == "" {
		return ProposeResult{}, errors.New("summary is required")
	}
	if in.ProjectID == "" {
		return ProposeResult{}, errors.New("project_id is required")
	}
	if in.KnowledgeDomain == "" {
		return ProposeResult{}, errors.New("knowledge_domain is required")
	}
	if in.SourceType == "" {
		in.SourceType = "manual"
	}
	if in.Confidence <= 0 {
		in.Confidence = 0.6
	}
	// Caller-supplied confidence is self-reported and must not be able to
	// self-promote a proposal past the quality gate. Cap it at the server's
	// publish threshold; lower values are preserved so low-confidence
	// proposals still fail the gate and wait for human review.
	if in.Confidence > s.MVP.ConfidencePublish {
		in.Confidence = s.MVP.ConfidencePublish
	}
	idemKey := ""
	if in.IdempotencyKey != "" {
		idemKey = "propose_idem:" + in.IdempotencyKey
		if existing, ok, err := s.St.GetSetting(ctx, idemKey); err == nil && ok && existing != "" {
			if k, kerr := s.St.GetKnowledge(ctx, existing); kerr == nil {
				return ProposeResult{KnowledgeID: k.ID, Status: k.Status}, nil
			}
		}
	}
	now := domain.Now()
	id := domain.NewID("k")
	k := domain.Knowledge{ID: id, NodeID: id, Title: truncateRunes(in.Title, 200), Summary: truncateRunes(in.Summary, 8000), ProjectID: in.ProjectID, KnowledgeDomain: in.KnowledgeDomain, PostID: in.PostID, ACLPolicyID: aclPolicyID, Status: "provisional", Confidence: in.Confidence, SourceType: in.SourceType, SourceSessionID: in.SessionID, Version: 1, Owner: "key:" + apiKeyID, ClaimKey: in.ClaimKey, ClaimValue: in.ClaimValue, ConflictState: "none", CreatedAt: now, UpdatedAt: now}
	k.AuthorityLevel, k.AuthorityReason = s.evaluateAuthority(ctx, k)
	evs := make([]domain.Evidence, 0, len(in.Evidence))
	// Only caller-supplied evidence is persisted. Never fabricate a "manual"
	// evidence row from the summary: a proposal without evidence must fail the
	// quality gate, stay provisional and receive a review ticket.
	for _, e := range in.Evidence {
		candidate := domain.Evidence{
			ID:               domain.NewID("ev"),
			KnowledgeID:      id,
			ChunkID:          strings.TrimSpace(e.ChunkID),
			EvidenceType:     e.EvidenceType,
			RefPath:          e.RefPath,
			PageNo:           e.PageNo,
			Quote:            e.Quote,
			SourceDocumentID: strings.TrimSpace(e.SourceDocumentID),
			ContentHash:      strings.TrimSpace(e.ContentHash),
		}
		verified, verr := s.VerifyEvidenceChain(ctx, candidate, aclPolicyID)
		if verr != nil {
			return ProposeResult{}, verr
		}
		evs = append(evs, verified)
	}
	decision := EvaluateQualityGate(k, evs, s.MVP.ConfidencePublish)
	if decision.Passed && !s.gate.allow() {
		decision.Passed = false
		decision.Reasons = append(decision.Reasons, "auto-publish circuit breaker is open")
	}
	if decision.Passed && !s.MVP.AutoPublishEnabled {
		decision.Passed = false
		decision.Reasons = append(decision.Reasons, "auto-publish disabled by admin")
	}
	vec64 := s.Embedder.Embed(k.Summary)
	if len(vec64) == 0 {
		return ProposeResult{}, errors.New("embedding returned an empty vector")
	}
	if dup, err := s.findNearDuplicate(ctx, in.ProjectID, in.KnowledgeDomain, aclPolicyID, k.Summary, vec64, k.ClaimKey, k.ClaimValue); err == nil && dup != nil {
		s.recordSessionBreakerOutcome(ctx, in.SessionID, breakerEventDuplicate, proposeActor, fmt.Sprintf("proposal duplicate_of=%s", dup.ID))
		return ProposeResult{KnowledgeID: dup.ID, Status: dup.Status, Next: "duplicate"}, nil
	}
	// R-08 same-session auto-publish breaker: while the session's breaker is
	// open, a proposal that would otherwise auto-publish (active/observed) is
	// held provisional with a review ticket and auto_publish_breaker_hold audit,
	// and never conflict-detected, indexed or published. Proposals without a
	// session id cannot be attributed and keep the existing behaviour.
	breakerHeld, breakerNote := s.autoPublishBreakerHold(ctx, in.SessionID, &decision)
	if decision.Passed {
		if s.MVP.ObservationHours > 0 {
			k.Status = "observed"
			due := time.Now().UTC().Add(time.Duration(s.MVP.ObservationHours) * time.Hour)
			dueS := due.Format(time.RFC3339Nano)
			k.ObservationUntil = &dueS
		} else {
			k.Status = "active"
		}
	}
	vec := make([]float32, len(vec64))
	for i := range vec64 {
		vec[i] = float32(vec64[i])
	}
	ch := domain.KnowledgeChunk{ID: domain.NewID("chunk"), KnowledgeID: id, ChunkIndex: 0, Content: k.Summary, ContentHash: sha256Hex([]byte(k.Summary)), Embedding: vec, ACLPolicyID: aclPolicyID}
	if err := s.St.SaveKnowledgeBundle(ctx, k, []domain.KnowledgeChunk{ch}, evs, "key:"+apiKeyID); err != nil {
		return ProposeResult{}, err
	}
	if idemKey != "" {
		_ = s.St.SetSetting(ctx, idemKey, id)
	}
	// R-03 governance hard gate: unresolved conflicts block auto-publish; LLM-enabled
	// conflicts may be auto-resolved (keep_old rejects the candidate here).
	if k.Status == "active" || k.Status == "observed" {
		openCount, rejected, cerr := s.DetectConflicts(ctx, k, vec64, proposeActor)
		if cerr != nil {
			// A detection failure must not silently publish conflicting knowledge.
			openCount = 1
			s.auditConflictDetectError(ctx, proposeActor, k, cerr, "proposal conflict detection failed")
			s.recordSessionBreakerOutcome(ctx, in.SessionID, breakerEventDetectorError, proposeActor, fmt.Sprintf("proposal knowledge=%s error=%s", k.ID, truncateRunes(cerr.Error(), 300)))
		}
		if rejected {
			_ = s.audit(ctx, proposeActor, "knowledge_conflict", "knowledge", k.ID, aclPolicyID, "allow", "rejected by LLM conflict resolution")
			s.recordSessionBreakerOutcome(ctx, in.SessionID, breakerEventConflictRejected, proposeActor, fmt.Sprintf("proposal knowledge=%s", k.ID))
			return ProposeResult{VersionID: id + "_v1", KnowledgeID: id, Status: "rejected", Next: "conflict_rejected"}, nil
		}
		if openCount > 0 {
			_, _ = s.St.UpdateKnowledgeStatus(ctx, k.ID, "provisional")
			_ = s.audit(ctx, proposeActor, "knowledge_conflict", "knowledge", k.ID, aclPolicyID, "allow", fmt.Sprintf("open_conflicts=%d", openCount))
			s.recordSessionBreakerOutcome(ctx, in.SessionID, breakerEventOpenConflict, proposeActor, fmt.Sprintf("proposal knowledge=%s open_conflicts=%d", k.ID, openCount))
			return ProposeResult{VersionID: id + "_v1", KnowledgeID: id, Status: "provisional", Next: "conflict"}, nil
		}
	}
	// Conflict auto-resolution may have merged content onto this candidate.
	// Reload the persisted row/chunk before indexing/publishing so the index and
	// Wiki reflect the merged summary (and rebuilt chunk 0), not the stale local copy.
	publishChunks := []domain.KnowledgeChunk{ch}
	if k.Status == "active" {
		if fresh, gerr := s.St.GetKnowledge(ctx, k.ID); gerr == nil {
			k = fresh
		}
		if freshChunks, gerr := s.St.GetKnowledgeChunks(ctx, k.ID); gerr == nil && len(freshChunks) > 0 {
			publishChunks = freshChunks
		}
	}
	if k.Status == "active" {
		if err := s.indexKnowledge(ctx, k, publishChunks); err != nil {
			s.rollbackPublish(ctx, k.ID)
			return ProposeResult{}, err
		}
	} else if k.Status == "observed" {
		// Held in the observation window; promoted later by PromoteObservations.
	} else {
		if err := s.createReviewTicket(ctx, k, decision, proposeActor); err != nil {
			return ProposeResult{}, err
		}
		if breakerHeld {
			s.auditAutoPublishBreakerHold(ctx, proposeActor, k.ID, aclPolicyID, in.SessionID, breakerNote, fmt.Sprintf("proposal=%s", k.ID))
		}
	}
	if k.Status == "active" {
		_ = s.connectKnowledge(ctx, k, publishChunks)
		if err := s.publishWiki(ctx, k); err != nil {
			s.rollbackPublish(ctx, k.ID)
			return ProposeResult{}, err
		}
		s.gate.record(true, s.MVP.CircuitBreakerPct)
	}
	_ = s.audit(ctx, proposeActor, "knowledge_propose", "knowledge", id, aclPolicyID, "allow", fmt.Sprintf("status=%s", k.Status))
	return ProposeResult{VersionID: id + "_v1", KnowledgeID: id, Status: k.Status, Next: "quality_gate"}, nil
}
