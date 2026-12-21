// Package service implements SEAN's M1 memory-loop use cases.
package service

import (
	"context"
	"fmt"
	"strings"

	"github.com/Jarcem/S.E.A.N/internal/config"
	"github.com/Jarcem/S.E.A.N/internal/search"
	"github.com/Jarcem/S.E.A.N/internal/store"
)

type Service struct {
	St       *store.Store
	Cfg      config.Config
	MVP      config.MVPConfig
	Embedder search.Embedder
}

func New(ctx context.Context, st *store.Store, cfg config.Config) (*Service, error) {
	s := &Service{St: st, Cfg: cfg, Embedder: search.NewHashEmbedder(cfg.EmbeddingDim)}
	raw, ok, err := st.GetSetting(ctx, "mvp_config")
	if err != nil {
		return nil, err
	}
	if ok {
		s.MVP, err = config.ParseMVPConfig(raw)
		if err != nil {
			return nil, err
		}
	} else {
		s.MVP = config.GenerateMVPConfig(cfg.ConfigSeed)
		if err := st.SetSetting(ctx, "mvp_config", s.MVP.JSON()); err != nil {
			return nil, err
		}
	}
	if _, err := st.EnsureActivationConfig(ctx, "global", "global"); err != nil {
		return nil, err
	}
	return s, nil
}

func (s *Service) SetMVPConfig(ctx context.Context, c config.MVPConfig, actor string) error {
	c.Seed = s.MVP.Seed // seed is immutable after first generation
	if err := c.Validate(); err != nil {
		return err
	}
	c.M1ConfigVersion = s.MVP.M1ConfigVersion + 1
	if err := s.St.SetSetting(ctx, "mvp_config", c.JSON()); err != nil {
		return err
	}
	s.MVP = c
	return s.audit(ctx, actor, "config_change", "mvp_config", "", "", "allow", "{\"version\":"+fmt.Sprint(c.M1ConfigVersion)+"}")
}

func (s *Service) audit(ctx context.Context, actor, action, resourceType, resourceID, aclID, decision, detail string) error {
	return s.St.InsertAudit(ctx, domainAudit(actor, action, resourceType, resourceID, aclID, decision, detail))
}

func (s *Service) SearchKnowledge(ctx context.Context, query string, opts SearchOptions, aclIDs []string) (*SearchResponse, error) {
	query = strings.TrimSpace(query)
	if query == "" {
		return nil, fmt.Errorf("query is required")
	}
	if opts.TopK <= 0 {
		opts.TopK = 10
	}
	if opts.TopK > 50 {
		opts.TopK = 50
	}
	rows, err := s.St.ListSearchableChunks(ctx, aclIDs, opts.ProjectID, opts.KnowledgeDomain)
	if err != nil {
		return nil, err
	}
	chunks := make([]search.Chunk, 0, len(rows))
	byID := make(map[string]domainView, len(rows))
	for _, r := range rows {
		chunks = append(chunks, search.Chunk{ID: r.Chunk.ID, KnowledgeID: r.Knowledge.ID, Text: r.Chunk.Content})
		byID[r.Knowledge.ID] = domainView{Knowledge: r.Knowledge, Chunk: r.Chunk}
	}
	if len(chunks) == 0 {
		return &SearchResponse{Results: []SearchItem{}, Total: 0, HasMore: false}, nil
	}
	weights := search.Weights{Vector: s.MVP.SearchVector, BM25: s.MVP.SearchBM25, Activation: s.MVP.SearchActivation}
	baseOpts := search.HybridOptions{Embedder: s.Embedder, Weights: weights}
	baseAll := search.HybridSearch(query, chunks, baseOpts)
	base := make([]search.KnowledgeResult, 0, len(baseAll))
	for _, r := range baseAll {
		if r.VectorScore > 0 || r.BM25Score > 0 {
			base = append(base, r)
		}
	}
	if len(base) == 0 {
		return &SearchResponse{Results: []SearchItem{}, Total: 0, HasMore: false}, nil
	}

	acfg, acfgErr := s.effectiveActivation(ctx, opts.ProjectID, opts.KnowledgeDomain)
	if acfgErr != nil {
		return nil, acfgErr
	}
	activationOn := acfg.Enabled
	if opts.ActivationEnabled != nil {
		activationOn = *opts.ActivationEnabled
	}
	act := map[string]float64{}
	if activationOn {
		edges, err := s.St.ListActivationEdges(ctx)
		if err != nil {
			return nil, err
		}
		g := buildActivationGraph(edges)
		seeds := make([]activationSeed, 0, min(len(base), 20))
		for i, r := range base {
			if i >= 20 {
				break
			}
			seeds = append(seeds, activationSeed{ID: r.KnowledgeID, Activation: 1.0})
		}
		lit := propagateActivation(g, seeds, activationParams(acfg), func(id string) bool { _, ok := byID[id]; return ok })
		for _, n := range lit {
			act[n.ID] = n.Activation
		}
	}
	finalChunks := make([]search.Chunk, len(chunks))
	for i, c := range chunks {
		c.Activation = act[c.KnowledgeID]
		finalChunks[i] = c
	}
	rawFinal := search.HybridSearch(query, finalChunks, search.HybridOptions{Embedder: s.Embedder, Weights: weights, BM25: search.DefaultBM25Params()})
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
		item := SearchItem{KnowledgeID: v.Knowledge.ID, NodeID: v.Knowledge.NodeID, Title: v.Knowledge.Title, Summary: v.Knowledge.Summary, Score: r.Score, VectorScore: r.VectorScore, BM25Score: r.BM25Score, ActivationScore: r.ActivationScore, SourceType: v.Knowledge.SourceType, Confidence: v.Knowledge.Confidence, ACLPolicyID: v.Knowledge.ACLPolicyID, Status: v.Knowledge.Status, ValidTo: v.Knowledge.ValidTo, Evidence: []domainEvidence{}}
		if opts.IncludeEvidence {
			ev, err := s.St.GetEvidenceForKnowledge(ctx, r.KnowledgeID)
			if err != nil {
				return nil, err
			}
			item.Evidence = ev
		}
		items = append(items, item)
	}
	return &SearchResponse{Results: items, Total: len(items), HasMore: hasMore}, nil
}
