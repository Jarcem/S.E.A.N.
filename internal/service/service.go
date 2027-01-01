// Package service implements SEAN's M1 memory-loop use cases.
package service

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/Jarcem/SEAN/internal/activation"
	"github.com/Jarcem/SEAN/internal/backend"
	"github.com/Jarcem/SEAN/internal/config"
	"github.com/Jarcem/SEAN/internal/domain"
	"github.com/Jarcem/SEAN/internal/embedding"
	"github.com/Jarcem/SEAN/internal/llm"
	"github.com/Jarcem/SEAN/internal/metrics"
	"github.com/Jarcem/SEAN/internal/scheduler"
	"github.com/Jarcem/SEAN/internal/search"
	"github.com/Jarcem/SEAN/internal/store"
	"github.com/Jarcem/SEAN/internal/wiki"
)

type Service struct {
	St        *store.Store
	Cfg       config.Config
	MVP       config.MVPConfig
	Embedder  embedding.Embedder
	LLM       *llm.Client
	Wiki      *wiki.Store
	Parse     backend.ParseBackend
	Search    backend.SearchBackend
	Sched     *scheduler.Store
	acache    activationCache
	gate      gateCircuit
	gateMu    sync.Mutex
	sessLease sessionLease
	breakerMu sync.Mutex
	// budgetMu serialises R-08 unified LLM budget records (settings JSON and
	// token counters); cacheMu guards the opt-in in-process response cache.
	budgetMu sync.Mutex
	cacheMu  sync.Mutex
	// backupMu serialises manual/scheduled backups and backup pruning so only
	// one backup or retention pass touches data/backups at a time.
	backupMu    sync.Mutex
	llmCache    *llmResponseCache
	llmCacheTTL time.Duration
	Metrics     metrics.Collector
	// updateCheckWake wakes the background release checker when the persisted
	// update-check config changes, so enabled/disabled and interval changes are
	// applied without waiting for the old timer or a restart.
	updateCheckWake chan struct{}
}

// ImportJobPayload is the scheduler payload for a source-import job.
type ImportJobPayload struct {
	JobID string `json:"job_id"`
}

// DistillTaskPayload is the scheduler payload for a distillation task.
type DistillTaskPayload struct {
	TaskID string `json:"task_id"`
}

// AttachScheduler wires a persistent job store so import/distillation work is
// enqueued through the retry executor instead of ad-hoc goroutines.
func (s *Service) AttachScheduler(jobs *scheduler.Store) { s.Sched = jobs }

// AttachMetrics wires the HTTP metric registry into the service layer so search and
// activation metrics can be recorded (R-12).
func (s *Service) AttachMetrics(c metrics.Collector) { s.Metrics = c }

func (s *Service) enqueue(ctx context.Context, jobType, id string, payload any) error {
	if s.Sched == nil {
		return nil
	}
	b, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	now := time.Now()
	return s.Sched.Enqueue(ctx, &scheduler.Job{ID: domain.NewID(id), Type: jobType, Payload: b, Status: scheduler.StatusPending, NextRunAt: now, CreatedAt: now, UpdatedAt: now})
}

func New(ctx context.Context, st *store.Store, cfg config.Config) (*Service, error) {
	if applied, err := ApplyStoredModelConfig(ctx, st, cfg); err != nil {
		return nil, err
	} else {
		cfg = applied
	}
	emb, err := embedding.NewFromConfig(embedding.Config{APIBase: cfg.EmbeddingAPIURL, APIKey: cfg.EmbeddingAPIKey, Model: cfg.EmbeddingModel, Dim: cfg.EmbeddingDim})
	if err != nil {
		return nil, err
	}
	if d := emb.Dimensions(); d > 0 {
		cfg.EmbeddingDim = d
	}
	s := &Service{St: st, Cfg: cfg, Embedder: emb, updateCheckWake: make(chan struct{}, 1)}
	if cfg.LLMAPIURL != "" {
		s.LLM = llm.NewClient(llm.Config{APIBase: cfg.LLMAPIURL, APIKey: cfg.LLMAPIKey, Model: cfg.LLMModel})
	}
	if cfg.SearchBackend == "lancedb" {
		workerBase := cfg.WorkerAddr
		if !strings.Contains(workerBase, "://") {
			workerBase = "http://" + workerBase
		}
		s.Parse = backend.NewBridgeParse(workerBase)
		s.Search = backend.NewBridgeSearch(workerBase)
	}
	if ws, err := wiki.New(filepath.Join(cfg.DataDir, "wiki")); err == nil {
		s.Wiki = ws
	}
	raw, ok, err := st.GetSetting(ctx, "mvp_config")
	if err != nil {
		return nil, err
	}
	if ok {
		s.MVP, err = config.ParseMVPConfig(raw)
		if err != nil {
			return nil, err
		}
		// Legacy token-budget configs are rewritten to the daily distillation
		// count limit once so the stored JSON matches the new schema.
		if strings.Contains(raw, "daily_token_budget") {
			_ = st.SetSetting(ctx, "mvp_config", s.MVP.JSON())
		}
	} else {
		s.MVP = config.DefaultMVPConfig()
		if err := st.SetSetting(ctx, "mvp_config", s.MVP.JSON()); err != nil {
			return nil, err
		}
	}
	s.loadGateCircuit(ctx)
	if _, err := st.EnsureActivationConfig(ctx, "global", "global"); err != nil {
		return nil, err
	}
	s.loadActivationSnapshot()
	// Detect an embedding model/dim switch (or first v5 start) before serving
	// requests so retrieval fails closed and reconcile can run the baseline
	// expected by `sean maintenance index rebuild --reembed` (§5.2.5).
	if err := s.initEmbeddingState(ctx); err != nil {
		return nil, err
	}
	return s, nil
}

func (s *Service) SetMVPConfig(ctx context.Context, c config.MVPConfig, actor string) error {
	c.Seed = s.MVP.Seed // seed is immutable after first generation
	// Normalise optional scope maps so legacy API clients that omit the new
	// fields persist empty maps rather than null.
	if c.ProjectDailyDistillLimits == nil {
		c.ProjectDailyDistillLimits = map[string]int{}
	}
	if c.DomainDailyDistillLimits == nil {
		c.DomainDailyDistillLimits = map[string]int{}
	}
	if c.ProjectDailyTokenLimits == nil {
		c.ProjectDailyTokenLimits = map[string]int{}
	}
	if c.DomainDailyTokenLimits == nil {
		c.DomainDailyTokenLimits = map[string]int{}
	}
	if err := c.Validate(); err != nil {
		return err
	}
	c.M1ConfigVersion = s.MVP.M1ConfigVersion + 1
	if err := s.St.SetSetting(ctx, "mvp_config", c.JSON()); err != nil {
		return err
	}
	s.MVP = c
	return s.audit(ctx, actor, "config_change", "mvp_config", "", "", "allow", fmt.Sprintf("version=%d", c.M1ConfigVersion))
}

func (s *Service) audit(ctx context.Context, actor, action, resourceType, resourceID, aclID, decision, detail string) error {
	return s.St.InsertAudit(ctx, domainAudit(actor, action, resourceType, resourceID, aclID, decision, detail))
}

// SearchKnowledge performs hybrid retrieval, optionally expanding through the
// SNN activation layer. When a LanceDB worker is configured (SearchBackend
// lancedb) retrieval comes from LanceDB; otherwise an in-process embedded index
// is used as an explicit development fallback.
func (s *Service) SearchKnowledge(ctx context.Context, query string, opts SearchOptions, aclIDs []string) (*SearchResponse, error) {
	query = strings.TrimSpace(query)
	start := time.Now()
	if query == "" {
		return nil, fmt.Errorf("query is required")
	}
	if opts.TopK <= 0 {
		opts.TopK = 10
	}
	if opts.TopK > 50 {
		opts.TopK = 50
	}
	opts.HintID = strings.TrimSpace(opts.HintID)
	opts.EntrySource = strings.TrimSpace(opts.EntrySource)
	opts.ContractVersion = strings.TrimSpace(opts.ContractVersion)
	if opts.ContractVersion == "" {
		opts.ContractVersion = "1"
	}
	// Fail closed while the derived index does not match the effective
	// embedding model/dim (rebuild required/failed or baseline pending): a new
	// query vector must never be matched against an old or partially rebuilt
	// index. This applies to both the LanceDB and embedded backends.
	if err := s.checkEmbeddingSearchReady(ctx); err != nil {
		return nil, err
	}
	// An optional hint_id must reference an existing hint event and (when the
	// hint recorded a session) the same session; it never gates searches that
	// omit hint_id.
	if err := s.validateSearchHint(ctx, opts.HintID, opts.SessionID); err != nil {
		return nil, err
	}
	// Online A/B: when an experiment is active, the server deterministically
	// assigns the arm and overrides activation_enabled; callers cannot self-select.
	if exp, err := s.LoadSearchExperiment(ctx); err == nil {
		if expID, arm, src, enabled, assigned := assignExperiment(exp, opts, time.Now().UTC()); assigned {
			opts.ExperimentID = expID
			opts.ExperimentArm = arm
			opts.AssignmentSource = src
			opts.ActivationEnabled = &enabled
		}
	}
	var resp *SearchResponse
	var err error
	if s.Search != nil {
		resp, err = s.searchLanceDB(ctx, query, opts, aclIDs)
	} else {
		resp, err = s.searchEmbedded(ctx, query, opts, aclIDs)
	}
	if err != nil {
		if s.Metrics != nil {
			s.Metrics.IncLabeled("search_error_total", map[string]string{"error_type": "error"})
		}
		return nil, err
	}
	if resp == nil {
		resp = &SearchResponse{Results: []SearchItem{}}
	}
	if s.Metrics != nil {
		activation := "off"
		if resp.ActivationEnabled {
			activation = "on"
		}
		s.Metrics.IncLabeled("search_requests_total", map[string]string{"activation": activation})
		s.Metrics.ObserveHistogram("search_latency_ms", map[string]string{"activation": activation}, float64(time.Since(start).Milliseconds()))
		activationOnly := 0
		for _, it := range resp.Results {
			if it.ActivationOnly {
				activationOnly++
			}
		}
		s.Metrics.ObserveHistogram("search_activation_only_items", map[string]string{}, float64(activationOnly))
	}
	resp.SearchID = domain.NewID("srch")
	resp.ServerElapsedMS = float64(time.Since(start).Microseconds()) / 1000.0
	s.recordSearchEvent(ctx, opts, resp)
	return resp, nil
}

func hasStringValue(list []string, want string) bool {
	for _, v := range list {
		if v == want {
			return true
		}
	}
	return false
}

// searchGovernanceAllows reports whether k may be surfaced by search for the
// caller's ACLs and optional project/domain/post scope. LanceDB worker hits are
// not trusted: every returned knowledge item and every activation candidate
// (seed or activation-only) is re-checked against the authoritative store
// record. An empty ACL list matches nothing, non active|provisional status is
// rejected, and a valid_to that is already past or cannot be parsed fails
// closed.
func searchGovernanceAllows(k domain.Knowledge, aclIDs []string, projectID, knowledgeDomain, postID string, now time.Time) bool {
	if !hasStringValue(aclIDs, k.ACLPolicyID) {
		return false
	}
	if k.Status != "active" && k.Status != "provisional" {
		return false
	}
	if k.ValidTo != nil {
		validTo, err := time.Parse(time.RFC3339Nano, *k.ValidTo)
		if err != nil || !validTo.After(now) {
			return false
		}
	}
	if projectID != "" && k.ProjectID != projectID {
		return false
	}
	if knowledgeDomain != "" && k.KnowledgeDomain != knowledgeDomain {
		return false
	}
	if postID != "" && k.PostID != postID {
		return false
	}
	return true
}

// activationAllowed returns the permission mask used for activation expansion.
// Unlike the initial seed set it is not limited to LanceDB hits: an authorized
// associated knowledge node may be surfaced by spreading activation even when
// it was not returned by the lexical/vector top-K query. It applies the same
// governance predicate as hit filtering so activation cannot bypass ACL,
// status, validity, project, domain, or post scoping.
func (s *Service) activationAllowed(ctx context.Context, aclIDs []string, projectID, knowledgeDomain, postID string, now time.Time) func(string) bool {
	cache := make(map[string]bool)
	return func(id string) bool {
		if v, ok := cache[id]; ok {
			return v
		}
		k, err := s.St.GetKnowledge(ctx, id)
		ok := err == nil && searchGovernanceAllows(k, aclIDs, projectID, knowledgeDomain, postID, now)
		cache[id] = ok
		return ok
	}
}

func (s *Service) searchLanceDB(ctx context.Context, query string, opts SearchOptions, aclIDs []string) (*SearchResponse, error) {
	if len(aclIDs) == 0 {
		// Fail closed: an empty ACL set must never reach the worker's unfiltered
		// query, nor rely on the worker to apply ACL filtering for us.
		mode := srgOff
		if acfg, err := s.effectiveActivation(ctx, opts.ProjectID, opts.KnowledgeDomain); err == nil {
			mode = selfReinforcementModeFor(acfg.SelfReinforcementGuard, opts.SessionID)
		}
		return emptySearchResponse(mode), nil
	}
	// Resolve the activation scope's guard switch up front so every early return
	// carries the explicit self-reinforcement marker.
	acfg, err := s.effectiveActivation(ctx, opts.ProjectID, opts.KnowledgeDomain)
	if err != nil {
		return nil, err
	}
	guardMode := selfReinforcementModeFor(acfg.SelfReinforcementGuard, opts.SessionID)
	vec := s.Embedder.Embed(query)
	candK := opts.TopK
	if candK < 20 {
		candK = 20
	}
	if candK > 50 {
		candK = 50
	}
	hits, err := s.Search.Search(ctx, backend.SearchQuery{Text: query, Vector: vec, TopK: candK, ACLPolicyIDs: aclIDs})
	if err != nil {
		return nil, err
	}
	if len(hits) == 0 {
		return emptySearchResponse(guardMode), nil
	}
	best := make(map[string]*backend.SearchHit)
	var order []string
	for i := range hits {
		h := hits[i]
		if h.KnowledgeID == "" {
			continue
		}
		if cur, ok := best[h.KnowledgeID]; !ok {
			cp := h
			best[h.KnowledgeID] = &cp
			order = append(order, h.KnowledgeID)
		} else if h.Score > cur.Score {
			cp := h
			best[h.KnowledgeID] = &cp
		}
	}
	if len(order) == 0 {
		return emptySearchResponse(guardMode), nil
	}
	// Rehydrate every candidate before it can be seeded or returned. The worker
	// may return hits for knowledge that is out of scope, expired, rejected, or
	// in another ACL; those candidates are dropped here so they never consume
	// seed slots or appear in the final result set.
	now := time.Now().UTC()
	allowedOrder := make([]string, 0, len(order))
	allowedKnowledge := make(map[string]domain.Knowledge, len(order))
	for _, id := range order {
		k, err := s.St.GetKnowledge(ctx, id)
		if err != nil {
			continue
		}
		if !searchGovernanceAllows(k, aclIDs, opts.ProjectID, opts.KnowledgeDomain, opts.PostID, now) {
			continue
		}
		// R-11: base results and activation seeds both come from allowedOrder;
		// excluded own-session unverified (or all unverified in degraded mode)
		// knowledge is dropped before either path.
		if guardMode.excludes(k, opts.SessionID) {
			continue
		}
		allowedKnowledge[id] = k
		allowedOrder = append(allowedOrder, id)
	}
	if len(allowedOrder) == 0 {
		return emptySearchResponse(guardMode), nil
	}
	activationOn := acfg.Enabled
	if opts.ActivationEnabled != nil {
		activationOn = *opts.ActivationEnabled
	}
	traceRequested := acfg.TraceEnabled
	if opts.TraceEnabled != nil {
		traceRequested = *opts.TraceEnabled
	}
	traceRequested = traceRequested && activationOn
	lowFactor, lowThreshold := s.governanceForSearch(ctx)
	openConflicts := s.openConflictSet(ctx)
	allowedForActivation := s.activationAllowedWithGuard(ctx, aclIDs, opts.ProjectID, opts.KnowledgeDomain, opts.PostID, now, guardMode, opts.SessionID)
	act := map[string]float64{}
	var seedIDs, litIDs []string
	pathSteps := make([]activation.PathStep, 0)
	var propagationDuration time.Duration
	if activationOn {
		g, err := s.activationGraph(ctx)
		if err != nil {
			return nil, err
		}
		seeds := make([]activationSeed, 0, min(len(allowedOrder), 20))
		for i, id := range allowedOrder {
			if i >= 20 {
				break
			}
			seeds = append(seeds, activationSeed{ID: id, Activation: 1.0})
			seedIDs = append(seedIDs, id)
		}
		var lit []activation.LitNode
		started := time.Now()
		if traceRequested {
			lit, pathSteps, err = g.PropagateWithTrace(seeds, activationParams(acfg), allowedForActivation, true)
		} else {
			lit = propagateActivation(g, seeds, activationParams(acfg), allowedForActivation)
		}
		propagationDuration = time.Since(started)
		if err != nil {
			return nil, err
		}
		for _, n := range lit {
			act[n.ID] = n.Activation
			litIDs = append(litIDs, n.ID)
		}
		if s.Metrics != nil {
			s.Metrics.ObserveHistogram("activation_lit_nodes", map[string]string{}, float64(len(litIDs)))
			s.Metrics.ObserveHistogram("activation_propagation_duration_ms", map[string]string{}, float64(propagationDuration)/float64(time.Millisecond))
		}
	}
	items := make([]SearchItem, 0, len(allowedOrder))
	for _, kid := range allowedOrder {
		h := best[kid]
		k := allowedKnowledge[kid]
		activationScore := act[kid]
		score := s.MVP.SearchVector*h.VectorScore + s.MVP.SearchBM25*h.BM25Score + s.MVP.SearchActivation*activationScore
		if k.Status == "provisional" {
			score *= lowFactor
		}
		if score <= 0 {
			continue
		}
		item := SearchItem{KnowledgeID: k.ID, NodeID: k.NodeID, Title: k.Title, Summary: k.Summary, Score: score, VectorScore: h.VectorScore, BM25Score: h.BM25Score, ActivationScore: activationScore, SourceType: k.SourceType, ProjectID: k.ProjectID, KnowledgeDomain: k.KnowledgeDomain, Confidence: k.Confidence, LowConfidence: k.Confidence < lowThreshold, ConflictOpen: openConflicts[k.ID], ACLPolicyID: k.ACLPolicyID, Status: k.Status, ValidTo: k.ValidTo, Evidence: []domainEvidence{}}
		if opts.IncludeEvidence {
			if ev, err := s.St.GetEvidenceForKnowledge(ctx, kid); err == nil {
				item.Evidence = ev
			}
		}
		items = append(items, item)
	}
	if activationOn {
		seenItems := make(map[string]struct{}, len(items))
		for _, it := range items {
			seenItems[it.KnowledgeID] = struct{}{}
		}
		for _, id := range litIDs {
			if _, ok := seenItems[id]; ok {
				continue
			}
			k, err := s.St.GetKnowledge(ctx, id)
			if err != nil {
				continue
			}
			if !searchGovernanceAllows(k, aclIDs, opts.ProjectID, opts.KnowledgeDomain, opts.PostID, now) {
				continue
			}
			if guardMode.excludes(k, opts.SessionID) {
				continue
			}
			activationScore := act[id]
			score := s.MVP.SearchActivation * activationScore
			if k.Status == "provisional" {
				score *= lowFactor
			}
			if score <= 0 {
				continue
			}
			item := SearchItem{KnowledgeID: k.ID, NodeID: k.NodeID, Title: k.Title, Summary: k.Summary, Score: score, ActivationScore: activationScore, ActivationOnly: true, SourceType: k.SourceType, ProjectID: k.ProjectID, KnowledgeDomain: k.KnowledgeDomain, Confidence: k.Confidence, LowConfidence: k.Confidence < lowThreshold, ConflictOpen: openConflicts[k.ID], ACLPolicyID: k.ACLPolicyID, Status: k.Status, ValidTo: k.ValidTo, Evidence: []domainEvidence{}}
			if opts.IncludeEvidence {
				if ev, err := s.St.GetEvidenceForKnowledge(ctx, id); err == nil {
					item.Evidence = ev
				}
			}
			items = append(items, item)
			seenItems[id] = struct{}{}
		}
	}
	sort.SliceStable(items, func(i, j int) bool { return items[i].Score > items[j].Score })
	hasMore := len(items) > opts.TopK
	if len(items) > opts.TopK {
		items = items[:opts.TopK]
	}
	var trace *string
	if traceRequested {
		t := domain.NewID("trace")
		trace = &t
		params, _ := json.Marshal(activationParams(acfg))
		seedJSON, _ := json.Marshal(seedIDs)
		litJSON, _ := json.Marshal(litIDs)
		pathJSON, _ := json.Marshal(pathSteps)
		_ = s.St.InsertActivationTrace(ctx, domain.ActivationTrace{TraceID: *trace, Query: query, ProjectID: opts.ProjectID, KnowledgeDomain: opts.KnowledgeDomain, SeedIDs: string(seedJSON), LitIDs: string(litJSON), Params: string(params), Path: string(pathJSON), DurationMS: propagationDuration.Milliseconds(), WeightVersion: s.activationWeightVersion(ctx), CreatedAt: domain.Now()})
	}
	if activationOn {
		s.recordCooccurrences(ctx, items)
	}
	return applySelfReinforcementResponse(&SearchResponse{Results: items, Total: len(items), HasMore: hasMore, ActivationTraceID: trace, ActivationEnabled: activationOn}, guardMode), nil
}

func (s *Service) searchEmbedded(ctx context.Context, query string, opts SearchOptions, aclIDs []string) (*SearchResponse, error) {
	acfg, err := s.effectiveActivation(ctx, opts.ProjectID, opts.KnowledgeDomain)
	if err != nil {
		return nil, err
	}
	guardMode := selfReinforcementModeFor(acfg.SelfReinforcementGuard, opts.SessionID)
	emb := search.NewHashEmbedder(s.Cfg.EmbeddingDim)
	rows, err := s.St.ListSearchableChunks(ctx, aclIDs, opts.ProjectID, opts.KnowledgeDomain, opts.PostID)
	if err != nil {
		return nil, err
	}
	// Embedded parity: the SQL candidate query is only a prefilter. Re-apply
	// the authoritative governance predicate (parsed/fail-closed valid_to, ACL,
	// status, project/domain/post) before any row can be seeded, expanded by
	// activation, or returned.
	now := time.Now().UTC()
	chunks := make([]search.Chunk, 0, len(rows))
	byID := make(map[string]domainView, len(rows))
	for _, r := range rows {
		if !searchGovernanceAllows(r.Knowledge, aclIDs, opts.ProjectID, opts.KnowledgeDomain, opts.PostID, now) {
			continue
		}
		// R-11: drop excluded own-session unverified (or all unverified in
		// degraded mode) knowledge before base scoring, activation seeding,
		// propagation and activation-only expansion.
		if guardMode.excludes(r.Knowledge, opts.SessionID) {
			continue
		}
		chunks = append(chunks, search.Chunk{ID: r.Chunk.ID, KnowledgeID: r.Knowledge.ID, Text: r.Chunk.Content})
		byID[r.Knowledge.ID] = domainView{Knowledge: r.Knowledge, Chunk: r.Chunk}
	}
	if len(chunks) == 0 {
		return emptySearchResponse(guardMode), nil
	}
	weights := search.Weights{Vector: s.MVP.SearchVector, BM25: s.MVP.SearchBM25, Activation: s.MVP.SearchActivation}
	baseAll := search.HybridSearch(query, chunks, search.HybridOptions{Embedder: emb, Weights: weights})
	base := make([]search.KnowledgeResult, 0, len(baseAll))
	for _, r := range baseAll {
		if r.VectorScore > 0 || r.BM25Score > 0 {
			base = append(base, r)
		}
	}
	if len(base) == 0 {
		return emptySearchResponse(guardMode), nil
	}
	activationOn := acfg.Enabled
	if opts.ActivationEnabled != nil {
		activationOn = *opts.ActivationEnabled
	}
	traceRequested := acfg.TraceEnabled
	if opts.TraceEnabled != nil {
		traceRequested = *opts.TraceEnabled
	}
	traceRequested = traceRequested && activationOn
	lowFactor, lowThreshold := s.governanceForSearch(ctx)
	openConflicts := s.openConflictSet(ctx)
	act := map[string]float64{}
	var seedIDs, litIDs []string
	pathSteps := make([]activation.PathStep, 0)
	var propagationDuration time.Duration
	if activationOn {
		g, err := s.activationGraph(ctx)
		if err != nil {
			return nil, err
		}
		seeds := make([]activationSeed, 0, min(len(base), 20))
		for i, r := range base {
			if i >= 20 {
				break
			}
			seeds = append(seeds, activationSeed{ID: r.KnowledgeID, Activation: 1.0})
			seedIDs = append(seedIDs, r.KnowledgeID)
		}
		var lit []activation.LitNode
		started := time.Now()
		if traceRequested {
			lit, pathSteps, err = g.PropagateWithTrace(seeds, activationParams(acfg), func(id string) bool { _, ok := byID[id]; return ok }, true)
		} else {
			lit = propagateActivation(g, seeds, activationParams(acfg), func(id string) bool { _, ok := byID[id]; return ok })
		}
		propagationDuration = time.Since(started)
		if err != nil {
			return nil, err
		}
		for _, n := range lit {
			act[n.ID] = n.Activation
			litIDs = append(litIDs, n.ID)
		}
		if s.Metrics != nil {
			s.Metrics.ObserveHistogram("activation_lit_nodes", map[string]string{}, float64(len(litIDs)))
			s.Metrics.ObserveHistogram("activation_propagation_duration_ms", map[string]string{}, float64(propagationDuration)/float64(time.Millisecond))
		}
	}
	finalChunks := make([]search.Chunk, len(chunks))
	for i, c := range chunks {
		c.Activation = act[c.KnowledgeID]
		finalChunks[i] = c
	}
	rawFinal := search.HybridSearch(query, finalChunks, search.HybridOptions{Embedder: emb, Weights: weights, BM25: search.DefaultBM25Params()})
	final := make([]search.KnowledgeResult, 0, len(rawFinal))
	for _, r := range rawFinal {
		if r.VectorScore > 0 || r.BM25Score > 0 || r.ActivationScore > 0 {
			final = append(final, r)
		}
	}
	hasMore := len(final) > opts.TopK
	if len(final) > opts.TopK {
		final = final[:opts.TopK]
	}
	items := make([]SearchItem, 0, len(final))
	for _, r := range final {
		v, ok := byID[r.KnowledgeID]
		if !ok {
			continue
		}
		score := r.Score
		if v.Knowledge.Status == "provisional" {
			score *= lowFactor
		}
		item := SearchItem{KnowledgeID: v.Knowledge.ID, NodeID: v.Knowledge.NodeID, Title: v.Knowledge.Title, Summary: v.Knowledge.Summary, Score: score, VectorScore: r.VectorScore, BM25Score: r.BM25Score, ActivationScore: r.ActivationScore, SourceType: v.Knowledge.SourceType, ProjectID: v.Knowledge.ProjectID, KnowledgeDomain: v.Knowledge.KnowledgeDomain, Confidence: v.Knowledge.Confidence, LowConfidence: v.Knowledge.Confidence < lowThreshold, ConflictOpen: openConflicts[v.Knowledge.ID], ACLPolicyID: v.Knowledge.ACLPolicyID, Status: v.Knowledge.Status, ValidTo: v.Knowledge.ValidTo, Evidence: []domainEvidence{}}
		item.ActivationOnly = item.ActivationScore > 0 && item.VectorScore == 0 && item.BM25Score == 0
		if opts.IncludeEvidence {
			if ev, err := s.St.GetEvidenceForKnowledge(ctx, r.KnowledgeID); err == nil {
				item.Evidence = ev
			}
		}
		items = append(items, item)
	}
	var trace *string
	if traceRequested {
		t := domain.NewID("trace")
		trace = &t
		params, _ := json.Marshal(activationParams(acfg))
		seedJSON, _ := json.Marshal(seedIDs)
		litJSON, _ := json.Marshal(litIDs)
		pathJSON, _ := json.Marshal(pathSteps)
		_ = s.St.InsertActivationTrace(ctx, domain.ActivationTrace{TraceID: *trace, Query: query, ProjectID: opts.ProjectID, KnowledgeDomain: opts.KnowledgeDomain, SeedIDs: string(seedJSON), LitIDs: string(litJSON), Params: string(params), Path: string(pathJSON), DurationMS: propagationDuration.Milliseconds(), WeightVersion: s.activationWeightVersion(ctx), CreatedAt: domain.Now()})
	}
	if activationOn {
		s.recordCooccurrences(ctx, items)
	}
	return applySelfReinforcementResponse(&SearchResponse{Results: items, Total: len(items), HasMore: hasMore, ActivationTraceID: trace, ActivationEnabled: activationOn}, guardMode), nil
}
