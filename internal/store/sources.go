package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/Jarcem/S.E.A.N/internal/domain"
)

const sourceDocCols = "id,original_filename,source_url,source_type,content_hash,mime_type,size_bytes,raw_file_ref,project_id,knowledge_domain,acl_policy_id,status,created_by,created_at,updated_at"

func scanSource(sc rowScanner) (domain.SourceDocument, error) {
	var d domain.SourceDocument
	err := sc.Scan(&d.ID, &d.OriginalFilename, &d.SourceURL, &d.SourceType, &d.ContentHash, &d.MimeType, &d.SizeBytes, &d.RawFileRef, &d.ProjectID, &d.KnowledgeDomain, &d.ACLPolicyID, &d.Status, &d.CreatedBy, &d.CreatedAt, &d.UpdatedAt)
	return d, err
}

func (s *Store) InsertSourceDocument(ctx context.Context, d domain.SourceDocument) error {
	_, err := s.exec(ctx, "INSERT INTO source_document("+sourceDocCols+") VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)", d.ID, d.OriginalFilename, d.SourceURL, d.SourceType, d.ContentHash, d.MimeType, d.SizeBytes, d.RawFileRef, d.ProjectID, d.KnowledgeDomain, d.ACLPolicyID, d.Status, d.CreatedBy, d.CreatedAt, d.UpdatedAt)
	return err
}

func (s *Store) GetSourceDocument(ctx context.Context, id string) (domain.SourceDocument, error) {
	d, err := scanSource(s.queryRow(ctx, "SELECT "+sourceDocCols+" FROM source_document WHERE id = ?", id))
	if errors.Is(err, sql.ErrNoRows) {
		return d, ErrNotFound
	}
	return d, err
}

func (s *Store) ListSourceDocuments(ctx context.Context) ([]domain.SourceDocument, error) {
	rows, err := s.query(ctx, "SELECT "+sourceDocCols+" FROM source_document ORDER BY created_at DESC, id DESC")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []domain.SourceDocument{}
	for rows.Next() {
		d, err := scanSource(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

func (s *Store) UpdateSourceDocumentStatus(ctx context.Context, id, status string) error {
	_, err := s.exec(ctx, "UPDATE source_document SET status = ?, updated_at = ? WHERE id = ?", status, domain.Now(), id)
	return err
}

const importJobCols = "id,source_document_id,status,attempt,error_message,triggered_by,created_at,started_at,finished_at"

func scanImportJob(sc rowScanner) (domain.SourceImportJob, error) {
	var j domain.SourceImportJob
	var st, fin sql.NullString
	err := sc.Scan(&j.ID, &j.SourceDocumentID, &j.Status, &j.Attempt, &j.ErrorMessage, &j.TriggeredBy, &j.CreatedAt, &st, &fin)
	j.StartedAt, j.FinishedAt = nullStr(st), nullStr(fin)
	return j, err
}

func (s *Store) InsertImportJob(ctx context.Context, j domain.SourceImportJob) error {
	_, err := s.exec(ctx, "INSERT INTO source_import_job("+importJobCols+") VALUES(?,?,?,?,?,?,?,?,?)", j.ID, j.SourceDocumentID, j.Status, j.Attempt, j.ErrorMessage, j.TriggeredBy, j.CreatedAt, j.StartedAt, j.FinishedAt)
	return err
}

func (s *Store) GetImportJob(ctx context.Context, id string) (domain.SourceImportJob, error) {
	j, err := scanImportJob(s.queryRow(ctx, "SELECT "+importJobCols+" FROM source_import_job WHERE id = ?", id))
	if errors.Is(err, sql.ErrNoRows) {
		return j, ErrNotFound
	}
	return j, err
}

func (s *Store) UpdateImportJob(ctx context.Context, j domain.SourceImportJob) error {
	_, err := s.exec(ctx, "UPDATE source_import_job SET status=?, attempt=?, error_message=?, started_at=?, finished_at=? WHERE id=?", j.Status, j.Attempt, j.ErrorMessage, j.StartedAt, j.FinishedAt, j.ID)
	return err
}

func (s *Store) ListImportJobs(ctx context.Context, limit int) ([]domain.SourceImportJob, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	rows, err := s.query(ctx, "SELECT "+importJobCols+" FROM source_import_job ORDER BY created_at DESC, id DESC LIMIT ?", limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []domain.SourceImportJob{}
	for rows.Next() {
		j, err := scanImportJob(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, j)
	}
	return out, rows.Err()
}

func (s *Store) FindSourceByHash(ctx context.Context, hash string) (domain.SourceDocument, error) {
	d, err := scanSource(s.queryRow(ctx, "SELECT "+sourceDocCols+" FROM source_document WHERE content_hash = ? ORDER BY created_at LIMIT 1", hash))
	if errors.Is(err, sql.ErrNoRows) {
		return d, ErrNotFound
	}
	return d, err
}

// ListSourceDocumentsByReference returns source documents whose id,
// original_filename or source_url equals ref, across all ACLs. Evidence
// verification filters the result by ACL and uses the cross-ACL matches to
// distinguish a claimed internal source from an external/manual reference.
func (s *Store) ListSourceDocumentsByReference(ctx context.Context, ref string) ([]domain.SourceDocument, error) {
	rows, err := s.query(ctx, "SELECT "+sourceDocCols+" FROM source_document WHERE id = ? OR original_filename = ? OR source_url = ? ORDER BY created_at, id", ref, ref, ref)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []domain.SourceDocument{}
	for rows.Next() {
		d, err := scanSource(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

func (s *Store) ReindexSource(ctx context.Context, id, actor string) (domain.SourceImportJob, error) {
	if _, err := s.GetSourceDocument(ctx, id); err != nil {
		return domain.SourceImportJob{}, fmt.Errorf("source %s: %w", id, err)
	}
	j := domain.SourceImportJob{ID: domain.NewID("job"), SourceDocumentID: id, Status: "queued", TriggeredBy: actor, CreatedAt: domain.Now()}
	if err := s.InsertImportJob(ctx, j); err != nil {
		return j, err
	}
	return j, nil
}
