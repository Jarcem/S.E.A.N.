package store

import (
	"context"
	"errors"
)

// NameCount is a generic grouped count for monitoring payloads.
type NameCount struct {
	Name  string `json:"name"`
	Count int    `json:"count"`
}

func (s *Store) groupCounts(ctx context.Context, table, column string) ([]NameCount, error) {
	rows, err := s.query(ctx, "SELECT "+column+", COUNT(*) FROM "+table+" GROUP BY "+column+" ORDER BY COUNT(*) DESC, "+column)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []NameCount{}
	for rows.Next() {
		var nc NameCount
		if err := rows.Scan(&nc.Name, &nc.Count); err != nil {
			return nil, err
		}
		out = append(out, nc)
	}
	return out, rows.Err()
}

func (s *Store) CountKnowledgeByStatus(ctx context.Context) ([]NameCount, error) {
	return s.groupCounts(ctx, "knowledge", "status")
}
func (s *Store) CountKnowledgeByDomain(ctx context.Context) ([]NameCount, error) {
	return s.groupCounts(ctx, "knowledge", "knowledge_domain")
}
func (s *Store) CountKnowledgeByProject(ctx context.Context) ([]NameCount, error) {
	return s.groupCounts(ctx, "knowledge", "project_id")
}
func (s *Store) CountImportJobsByStatus(ctx context.Context) ([]NameCount, error) {
	return s.groupCounts(ctx, "source_import_job", "status")
}
func (s *Store) CountSchedulerJobsByStatus(ctx context.Context) ([]NameCount, error) {
	return s.groupCounts(ctx, "scheduler_job", "status")
}
func (s *Store) CountReviewTicketsByStatus(ctx context.Context) ([]NameCount, error) {
	return s.groupCounts(ctx, "decision_ticket", "status")
}
func (s *Store) CountAPIKeysByStatus(ctx context.Context) ([]NameCount, error) {
	return s.groupCounts(ctx, "api_key", "status")
}

func (s *Store) countTable(ctx context.Context, table string) (int, error) {
	var n int
	err := s.queryRow(ctx, "SELECT COUNT(*) FROM "+table).Scan(&n)
	return n, err
}
func (s *Store) CountSourceDocuments(ctx context.Context) (int, error) {
	return s.countTable(ctx, "source_document")
}
func (s *Store) CountChunks(ctx context.Context) (int, error) {
	return s.countTable(ctx, "knowledge_chunk")
}
func (s *Store) CountEvidence(ctx context.Context) (int, error) {
	return s.countTable(ctx, "evidence")
}
func (s *Store) CountActivationNodes(ctx context.Context) (int, error) {
	return s.countTable(ctx, "activation_node")
}
func (s *Store) CountActivationEdges(ctx context.Context) (int, error) {
	return s.countTable(ctx, "activation_edge")
}

// CountObservationDue counts observed knowledge whose observation deadline has passed.
func (s *Store) CountObservationDue(ctx context.Context, cutoff string) (int, error) {
	var n int
	err := s.queryRow(ctx, "SELECT COUNT(*) FROM knowledge WHERE status = 'observed' AND observation_until IS NOT NULL AND observation_until <= ?", cutoff).Scan(&n)
	return n, err
}

// ErrTableMissing is a sentinel used to soften optional-table monitoring queries.
var ErrTableMissing = errors.New("table missing")
