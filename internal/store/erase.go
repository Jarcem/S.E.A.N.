package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/Jarcem/SEAN/internal/domain"
)

// KnowledgeEraseResult reports the residual cleanup performed while erasing
// one knowledge item. The service uses it to remove the LLM-Wiki page and the
// raw source file after the database transaction commits.
type KnowledgeEraseResult struct {
	KnowledgeID           string
	NodeID                string
	SourceDocumentID      string
	SourceDocumentDeleted bool
	RawFileRef            string
	SearchRefsScrubbed    int
	HintRefsScrubbed      int
}

// DeleteKnowledgeByID hard-deletes one knowledge item and every residual row
// that references it, including version snapshots, Wiki read models/drafts/
// change events, classification/conflict history, feedback, decision tickets,
// activation graph state, search/hint payload references and (when no other
// knowledge item references it) its source document and import jobs. It
// implements the right-to-erasure path (R-05). Use EraseKnowledge when the
// caller also needs the raw source file path / wiki node id for cleanup.
func (s *Store) DeleteKnowledgeByID(ctx context.Context, id string) error {
	_, err := s.EraseKnowledge(ctx, id)
	return err
}

// EraseKnowledge deletes one knowledge item and all residual rows in a single
// transaction. The returned result carries the LLM-Wiki node id and, when the
// last reference to its source document was removed, the raw file path so the
// caller can delete the file and unlink the Wiki page after the commit.
func (s *Store) EraseKnowledge(ctx context.Context, id string) (KnowledgeEraseResult, error) {
	res := KnowledgeEraseResult{KnowledgeID: id}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return res, err
	}
	defer func() { _ = tx.Rollback() }()

	var nodeID, sourceDocID string
	err = tx.QueryRowContext(ctx, qForBackend(s.Backend, "SELECT node_id, source_document_id FROM knowledge WHERE id = ?"), id).Scan(&nodeID, &sourceDocID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return res, fmt.Errorf("inspect knowledge %s for erase: %w", id, err)
	}
	res.NodeID = nodeID
	res.SourceDocumentID = sourceDocID
	if res.NodeID == "" {
		res.NodeID = id
	}

	searchRefs, hintRefs, err := eraseKnowledgeRowsTx(ctx, tx, s.Backend, id, res.NodeID)
	if err != nil {
		return res, err
	}
	res.SearchRefsScrubbed = searchRefs
	res.HintRefsScrubbed = hintRefs

	if sourceDocID != "" {
		var remaining int
		if err := tx.QueryRowContext(ctx, qForBackend(s.Backend, "SELECT COUNT(*) FROM knowledge WHERE source_document_id = ?"), sourceDocID).Scan(&remaining); err != nil {
			return res, fmt.Errorf("count remaining source references for %s: %w", sourceDocID, err)
		}
		if remaining == 0 {
			var rawRef string
			err := tx.QueryRowContext(ctx, qForBackend(s.Backend, "SELECT raw_file_ref FROM source_document WHERE id = ?"), sourceDocID).Scan(&rawRef)
			switch {
			case err == nil:
				res.SourceDocumentDeleted = true
				res.RawFileRef = rawRef
			case errors.Is(err, sql.ErrNoRows):
				// The source row is already gone; still remove orphan jobs below.
			default:
				return res, fmt.Errorf("load source document %s for erase: %w", sourceDocID, err)
			}
			stmts := []string{
				"DELETE FROM source_import_job WHERE source_document_id = ?",
				"DELETE FROM source_document WHERE id = ?",
			}
			for _, stmt := range stmts {
				if _, err := tx.ExecContext(ctx, qForBackend(s.Backend, stmt), sourceDocID); err != nil {
					return res, fmt.Errorf("delete source document %s: %w", sourceDocID, err)
				}
			}
		}
	}

	if err := tx.Commit(); err != nil {
		return KnowledgeEraseResult{}, fmt.Errorf("commit knowledge erase %s: %w", id, err)
	}
	return res, nil
}

// eraseKnowledgeRowsTx removes every row keyed by knowledge id (or its
// activation node id) inside an existing transaction. It returns the number of
// search_event result references and wiki_hint_event hint references scrubbed,
// plus any error. Source-document cleanup is intentionally left to the caller.
func eraseKnowledgeRowsTx(ctx context.Context, tx *sql.Tx, backend, id, nodeID string) (searchRefs, hintRefs int, err error) {
	if nodeID == "" {
		nodeID = id
	}
	args := []any{id}
	if nodeID != id {
		args = append(args, nodeID)
	}
	inIDs := "(" + placeholders(len(args)) + ")"
	nodeArgs := append([]any{}, args...)

	stmts := []struct {
		q    string
		args []any
	}{
		{"DELETE FROM knowledge_version_chunk WHERE knowledge_id = ?", []any{id}},
		{"DELETE FROM wiki_summary_card WHERE knowledge_id = ?", []any{id}},
		{"DELETE FROM wiki_draft WHERE knowledge_id = ?", []any{id}},
		{"DELETE FROM wiki_change_event WHERE knowledge_id = ?", []any{id}},
		{"DELETE FROM knowledge_classification WHERE knowledge_id = ?", []any{id}},
		{"DELETE FROM knowledge_conflict WHERE knowledge_id = ? OR other_knowledge_id = ?", []any{id, id}},
		{"DELETE FROM search_feedback WHERE knowledge_id = ?", []any{id}},
		{"DELETE FROM evidence WHERE knowledge_id = ?", []any{id}},
		{"DELETE FROM knowledge_chunk WHERE knowledge_id = ?", []any{id}},
		{"DELETE FROM knowledge_version WHERE knowledge_id = ?", []any{id}},
		{"DELETE FROM activation_edge WHERE src_id IN " + inIDs + " OR dst_id IN " + inIDs, append(append([]any{}, args...), args...)},
		{"DELETE FROM activation_node WHERE node_id IN " + inIDs, nodeArgs},
		{"DELETE FROM activation_cooccurrence WHERE src_id IN " + inIDs + " OR dst_id IN " + inIDs, append(append([]any{}, args...), args...)},
		{"DELETE FROM decision_ticket WHERE knowledge_id = ?", []any{id}},
		{"DELETE FROM knowledge WHERE id = ?", []any{id}},
	}
	// Tables added by parallel R-02 work may not exist on older databases or
	// on branches that merge before R-02; erase them only when present.
	optional := []struct {
		table string
		q     string
	}{
		{"error_citation_review", "DELETE FROM error_citation_review WHERE knowledge_id = ?"},
	}
	for _, opt := range optional {
		ok, err := tableExistsTx(ctx, tx, backend, opt.table)
		if err != nil {
			return 0, 0, fmt.Errorf("inspect optional table %s: %w", opt.table, err)
		}
		if ok {
			stmts = append(stmts, struct {
				q    string
				args []any
			}{opt.q, []any{id}})
		}
	}
	for _, st := range stmts {
		if _, err := tx.ExecContext(ctx, qForBackend(backend, st.q), st.args...); err != nil {
			return 0, 0, fmt.Errorf("delete knowledge %s rows: %w", id, err)
		}
	}
	// Erasure deliberately leaves knowledge_index_state untouched: it neither
	// deletes an existing state row nor creates one. The service deletes the
	// derived index entry first and removes the state row only after that
	// succeeds; when index deletion fails the existing state row stays behind
	// as an orphan for reconcile to retry (R-05). Legacy data that never had a
	// state row is covered by the first reconcile baseline.

	searchRefs, err = scrubSearchEventsTx(ctx, tx, backend, id)
	if err != nil {
		return 0, 0, err
	}
	hintRefs, err = scrubWikiHintEventsTx(ctx, tx, backend, id)
	if err != nil {
		return 0, 0, err
	}
	return searchRefs, hintRefs, nil
}

// scrubSearchEventsTx removes every reference to knowledgeID from
// search_event.results and decrements result_count / activation_only_count by
// the number of removed items. Invalid JSON rows are left untouched rather
// than rewriting data we cannot parse.
func scrubSearchEventsTx(ctx context.Context, tx *sql.Tx, backend, knowledgeID string) (int, error) {
	rows, err := tx.QueryContext(ctx, qForBackend(backend, "SELECT id,results,result_count,activation_only_count FROM search_event WHERE results LIKE ?"), "%"+knowledgeID+"%")
	if err != nil {
		return 0, fmt.Errorf("scan search events for %s: %w", knowledgeID, err)
	}
	type update struct {
		id            string
		results       string
		resultCount   int
		activationCnt int
	}
	var updates []update
	scrubbed := 0
	for rows.Next() {
		var id, raw string
		var resultCount, activationOnly int
		if err := rows.Scan(&id, &raw, &resultCount, &activationOnly); err != nil {
			rows.Close()
			return 0, err
		}
		var refs []domain.SearchResultRef
		if err := json.Unmarshal([]byte(raw), &refs); err != nil {
			continue
		}
		kept := make([]domain.SearchResultRef, 0, len(refs))
		removed, removedActivation := 0, 0
		for _, ref := range refs {
			if ref.KnowledgeID == knowledgeID {
				removed++
				if ref.ActivationOnly {
					removedActivation++
				}
				continue
			}
			kept = append(kept, ref)
		}
		if removed == 0 {
			continue
		}
		encoded, err := json.Marshal(kept)
		if err != nil {
			continue
		}
		newResultCount := resultCount - removed
		if newResultCount < 0 {
			newResultCount = 0
		}
		newActivationCount := activationOnly - removedActivation
		if newActivationCount < 0 {
			newActivationCount = 0
		}
		updates = append(updates, update{id: id, results: string(encoded), resultCount: newResultCount, activationCnt: newActivationCount})
		scrubbed += removed
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return 0, err
	}
	rows.Close()
	for _, u := range updates {
		if _, err := tx.ExecContext(ctx, qForBackend(backend, "UPDATE search_event SET results = ?, result_count = ?, activation_only_count = ? WHERE id = ?"), u.results, u.resultCount, u.activationCnt, u.id); err != nil {
			return 0, fmt.Errorf("scrub search event %s: %w", u.id, err)
		}
	}
	return scrubbed, nil
}

// scrubWikiHintEventsTx removes references to knowledgeID from cached
// wiki_hint_event payloads (title/summary snippets are derived content) and
// decrements hint_count accordingly. Invalid JSON rows are skipped.
func scrubWikiHintEventsTx(ctx context.Context, tx *sql.Tx, backend, knowledgeID string) (int, error) {
	rows, err := tx.QueryContext(ctx, qForBackend(backend, "SELECT id,hints,hint_count FROM wiki_hint_event WHERE hints LIKE ?"), "%"+knowledgeID+"%")
	if err != nil {
		return 0, fmt.Errorf("scan wiki hint events for %s: %w", knowledgeID, err)
	}
	type update struct {
		id        string
		hints     string
		hintCount int
	}
	var updates []update
	scrubbed := 0
	for rows.Next() {
		var id, raw string
		var hintCount int
		if err := rows.Scan(&id, &raw, &hintCount); err != nil {
			rows.Close()
			return 0, err
		}
		var hints []domain.WikiHintItem
		if err := json.Unmarshal([]byte(raw), &hints); err != nil {
			continue
		}
		kept := make([]domain.WikiHintItem, 0, len(hints))
		removed := 0
		for _, h := range hints {
			if h.KnowledgeID == knowledgeID {
				removed++
				continue
			}
			kept = append(kept, h)
		}
		if removed == 0 {
			continue
		}
		encoded, err := json.Marshal(kept)
		if err != nil {
			continue
		}
		newCount := hintCount - removed
		if newCount < 0 {
			newCount = 0
		}
		updates = append(updates, update{id: id, hints: string(encoded), hintCount: newCount})
		scrubbed += removed
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return 0, err
	}
	rows.Close()
	for _, u := range updates {
		if _, err := tx.ExecContext(ctx, qForBackend(backend, "UPDATE wiki_hint_event SET hints = ?, hint_count = ? WHERE id = ?"), u.hints, u.hintCount, u.id); err != nil {
			return 0, fmt.Errorf("scrub wiki hint event %s: %w", u.id, err)
		}
	}
	return scrubbed, nil
}

// tableExistsTx reports whether table exists in the current backend. It is
// used only for optional tables owned by parallel features so R-05 erasure
// remains portable across branches/databases that predate them.
func tableExistsTx(ctx context.Context, tx *sql.Tx, backend, table string) (bool, error) {
	var n int
	var err error
	if backend == "postgres" {
		err = tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM information_schema.tables WHERE table_schema = 'public' AND table_name = $1", table).Scan(&n)
	} else {
		err = tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = ?", table).Scan(&n)
	}
	return n > 0, err
}
