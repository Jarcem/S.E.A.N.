package service

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/Jarcem/SEAN/internal/domain"
	"github.com/Jarcem/SEAN/internal/store"
)

// rollbackVersionStatus maps a recorded knowledge_version status to the
// lifecycle status a rollback restores. Legacy rows record "published" for
// newly seeded items, which is the active state. rejected/expired versions are
// restored as provisional so rolled-back content does not stay terminally
// hidden or expire immediately; observed is preserved, and unknown/empty
// statuses fall back to provisional (never silently active).
func rollbackVersionStatus(status string) string {
	switch strings.TrimSpace(status) {
	case "active", "published":
		return "active"
	case "provisional":
		return "provisional"
	case "rejected", "expired":
		return "provisional"
	case "observed":
		return "observed"
	default:
		return "provisional"
	}
}

// RollbackKnowledgeVersion restores a knowledge item to an earlier recorded
// knowledge_version (R-04). It restores title, summary, status and version
// number from the target version and restores the chunk set from its
// knowledge_version_chunk snapshot; legacy versions without a snapshot fall
// back to rebuilding chunk 0 from the restored summary (re-embedded) while
// preserving the other current chunks. project_id, knowledge_domain, valid_to
// and confidence are intentionally kept at their current values because the
// knowledge_version table never recorded them.
//
// When the restored status is active the chunk set is (re)indexed and the
// LLM-Wiki page is republished; otherwise the item is removed from the search
// index (its content is still restored in SQL, and non searchable statuses are
// filtered by the search governance predicate). A knowledge_version_rollback
// audit event records the from/to versions. Versions newer than the target are
// trimmed by the restore, so the chain stays contiguous.
func (s *Service) RollbackKnowledgeVersion(ctx context.Context, id string, targetVersion int, actor string) (domain.Knowledge, error) {
	actor = strings.TrimSpace(actor)
	if actor == "" {
		actor = "system"
	}
	k, err := s.St.GetKnowledge(ctx, id)
	if err != nil {
		return domain.Knowledge{}, err
	}
	if targetVersion <= 0 {
		return domain.Knowledge{}, fmt.Errorf("version must be a positive integer, got %d", targetVersion)
	}
	if targetVersion == k.Version {
		return domain.Knowledge{}, fmt.Errorf("knowledge %s is already at version %d; nothing to roll back", id, targetVersion)
	}
	if targetVersion > k.Version {
		return domain.Knowledge{}, fmt.Errorf("target version %d is newer than current version %d", targetVersion, k.Version)
	}
	snap, err := s.St.GetKnowledgeVersion(ctx, k.ID, targetVersion)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return domain.Knowledge{}, fmt.Errorf("knowledge version %d not found for %s: %w", targetVersion, id, store.ErrNotFound)
		}
		return domain.Knowledge{}, err
	}

	restored := k
	restored.Title = snap.Title
	restored.Summary = snap.Summary
	restored.Status = rollbackVersionStatus(snap.Status)
	restored.Version = targetVersion
	restored.UpdatedAt = domain.Now()
	// project_id / knowledge_domain / valid_to / confidence are not recorded in
	// knowledge_version, so rolling back content and status never rewrites them.
	// ACL ownership is not versioned either: restored chunks keep the current
	// knowledge ACL so a rollback can never move content across ACL domains.

	snapChunks, err := s.St.GetKnowledgeVersionChunks(ctx, k.ID, targetVersion)
	if err != nil {
		return domain.Knowledge{}, err
	}
	usesSnapshot := len(snapChunks) > 0

	// Reject an active restore we cannot make searchable/published before any
	// database mutation, so shared defaults and the index never diverge.
	if restored.Status == "active" && s.Wiki == nil {
		return domain.Knowledge{}, errors.New("LLM-Wiki is not available; cannot publish the restored active version")
	}

	var legacyChunk *domain.KnowledgeChunk
	if usesSnapshot {
		if restored.Status == "active" {
			for _, c := range snapChunks {
				if len(c.Embedding) == 0 {
					return domain.Knowledge{}, fmt.Errorf("knowledge version %d chunk %d has no embedding; cannot restore an active version", targetVersion, c.ChunkIndex)
				}
			}
		}
	} else {
		// Legacy version without a chunk snapshot: rebuild chunk 0 from the
		// restored summary and re-embed it before touching the database, keeping
		// any sibling chunks untouched. A knowledge item that currently has no
		// chunks gets a fresh chunk 0 so the restored summary stays searchable.
		vec, verr := s.embedEditedSummary(restored.Summary)
		if verr != nil {
			return domain.Knowledge{}, fmt.Errorf("embed restored summary: %w", verr)
		}
		chunks, cerr := s.St.GetKnowledgeChunks(ctx, k.ID)
		if cerr != nil {
			return domain.Knowledge{}, cerr
		}
		if len(chunks) > 0 {
			c := chunks[0]
			c.Content = restored.Summary
			c.ContentHash = sha256Hex([]byte(restored.Summary))
			c.Embedding = vec
			legacyChunk = &c
		} else {
			legacyChunk = &domain.KnowledgeChunk{
				ID:          domain.NewID("chunk"),
				KnowledgeID: k.ID,
				ChunkIndex:  0,
				Content:     restored.Summary,
				ContentHash: sha256Hex([]byte(restored.Summary)),
				Embedding:   vec,
				ACLPolicyID: k.ACLPolicyID,
			}
		}
	}

	if err := s.St.RestoreKnowledgeVersion(ctx, restored, legacyChunk); err != nil {
		return domain.Knowledge{}, err
	}

	fromVersion := k.Version
	if restored.Status == "active" {
		restoredChunks, cerr := s.St.GetKnowledgeChunks(ctx, k.ID)
		if cerr != nil {
			_ = s.audit(ctx, actor, "knowledge_version_rollback", "knowledge", k.ID, k.ACLPolicyID, "deny",
				fmt.Sprintf("from_version=%d to_version=%d sync_error=%s", fromVersion, targetVersion, cerr.Error()))
			return domain.Knowledge{}, cerr
		}
		// The restored chunk set is complete, so the index sync replaces stale
		// rows for this knowledge id (chunks that existed only in newer
		// versions cannot linger). While an embedding rebuild is pending the
		// write is skipped and the dirty state is healed by the baseline.
		allowed, aerr := s.embeddingIndexWritesAllowed(ctx)
		if aerr != nil {
			_ = s.audit(ctx, actor, "knowledge_version_rollback", "knowledge", k.ID, k.ACLPolicyID, "deny",
				fmt.Sprintf("from_version=%d to_version=%d index_state_error=%s", fromVersion, targetVersion, aerr.Error()))
			return domain.Knowledge{}, aerr
		}
		if allowed && s.Search != nil {
			if len(restoredChunks) > 0 {
				if ierr := s.replaceIndexKnowledge(ctx, restored, restoredChunks); ierr != nil {
					_ = s.audit(ctx, actor, "knowledge_version_rollback", "knowledge", k.ID, k.ACLPolicyID, "deny",
						fmt.Sprintf("from_version=%d to_version=%d index_error=%s", fromVersion, targetVersion, ierr.Error()))
					return domain.Knowledge{}, ierr
				}
			} else if derr := s.deleteIndexedKnowledge(ctx, []string{k.ID}); derr != nil {
				_ = s.audit(ctx, actor, "knowledge_version_rollback", "knowledge", k.ID, k.ACLPolicyID, "deny",
					fmt.Sprintf("from_version=%d to_version=%d index_delete_error=%s", fromVersion, targetVersion, derr.Error()))
				return domain.Knowledge{}, derr
			}
		}
		if werr := s.publishWiki(ctx, restored); werr != nil {
			_ = s.audit(ctx, actor, "knowledge_version_rollback", "knowledge", k.ID, k.ACLPolicyID, "deny",
				fmt.Sprintf("from_version=%d to_version=%d wiki_error=%s", fromVersion, targetVersion, werr.Error()))
			return domain.Knowledge{}, werr
		}
	} else {
		if derr := s.deleteIndexedKnowledge(ctx, []string{k.ID}); derr != nil {
			_ = s.audit(ctx, actor, "knowledge_version_rollback", "knowledge", k.ID, k.ACLPolicyID, "deny",
				fmt.Sprintf("from_version=%d to_version=%d index_delete_error=%s", fromVersion, targetVersion, derr.Error()))
			return domain.Knowledge{}, derr
		}
	}

	_ = s.audit(ctx, actor, "knowledge_version_rollback", "knowledge", k.ID, k.ACLPolicyID, "allow",
		fmt.Sprintf("from_version=%d to_version=%d previous_status=%s restored_status=%s snapshot=%t", fromVersion, targetVersion, k.Status, restored.Status, usesSnapshot))
	return restored, nil
}
