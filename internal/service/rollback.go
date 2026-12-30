package service

import (
	"context"
	"errors"
	"strings"
)

// RollbackWikiVersion reverts a node LLM-Wiki ref to an ancestor commit and
// marks the linked knowledge provisional so it is no longer served. An empty
// commitHash means "roll back one version" (the immediate ancestor).
func (s *Service) RollbackWikiVersion(ctx context.Context, nodeID, commitHash, actor string) (string, error) {
	if s.Wiki == nil {
		return "", errors.New("LLM-Wiki is not available")
	}
	versions, err := s.Wiki.Log(nodeID)
	if err != nil {
		return "", err
	}
	if len(versions) < 2 {
		return "", errors.New("node has fewer than two versions; nothing to roll back to")
	}
	commitHash = strings.TrimSpace(commitHash)
	if commitHash == "" {
		commitHash = versions[1].CommitHash
	}
	if err := s.Wiki.Rollback(nodeID, commitHash); err != nil {
		return "", err
	}
	k, kerr := s.St.GetKnowledgeByNode(ctx, nodeID)
	if kerr != nil {
		_ = s.audit(ctx, actor, "wiki_rollback", "wiki", nodeID, "", "allow", "commit="+commitHash)
		return "", nil
	}
	_, _ = s.St.UpdateKnowledgeStatus(ctx, k.ID, "provisional")
	s.refreshAuthority(ctx, &k)
	_, _ = s.St.UpdateKnowledgeAuthority(ctx, k.ID, k.AuthorityLevel, k.AuthorityReason)
	if s.Search != nil {
		_ = s.Search.DeleteKnowledge(ctx, []string{k.ID})
	}
	_ = s.audit(ctx, actor, "knowledge_rollback", "knowledge", k.ID, k.ACLPolicyID, "allow", "commit="+commitHash)
	return k.ID, nil
}
