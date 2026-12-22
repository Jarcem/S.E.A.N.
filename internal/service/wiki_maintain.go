package service

import (
	"context"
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
