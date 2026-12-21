'''LanceDB-backed vector store with full-text and hybrid retrieval.

Chunks are persisted to a single table ``chunks`` with a fixed-size float32
``vector`` column plus a full-text index on ``text``. Retrieval runs up to
three LanceDB queries and merges them per id so each result carries:

* ``vector_score``   - similarity derived from the pure vector query (L2 distance),
* ``bm25_score``     - the pure full-text query score,
* ``score``          - the fused hybrid relevance score (or a normalized
  vector/BM25 blend when hybrid is unavailable),
* ``retrieval_score``- alias of ``score`` for the Go SNN activation layer.

LanceDB is imported lazily so ``/health`` and ``/parse`` keep working when it
is missing; index/search/delete then return HTTP 503.
'''

import json
import logging
import os
from typing import Any, Dict, List, Optional, Tuple

import pyarrow as pa

log = logging.getLogger('sean_worker.vectorstore')


class VectorStoreError(RuntimeError):
    pass


def _pick(row: Dict[str, Any], *names: str) -> Any:
    for name in names:
        if name in row and row[name] is not None:
            return row[name]
    return None


def _in_clause(column: str, values: List[str]) -> str:
    q = chr(39)
    quoted = ', '.join(q + str(v).replace(q, q + q) + q for v in values)
    return f'{column} IN ({quoted})'


class VectorStore:
    def __init__(self, db_path: str, table_name: str, embedding_dim: int):
        try:
            import lancedb
        except Exception as exc:
            raise VectorStoreError('lancedb is not installed') from exc
        self._lancedb = lancedb
        self._db_path = db_path
        self._table_name = table_name
        self._embedding_dim = int(embedding_dim)
        if self._embedding_dim <= 0:
            raise VectorStoreError('EMBEDDING_DIM must be positive')
        os.makedirs(db_path, exist_ok=True)
        self._db = lancedb.connect(db_path)
        self._table = self._ensure_table()
        self._ensure_indexes()

    def _schema(self) -> pa.Schema:
        return pa.schema([
            pa.field('id', pa.string()),
            pa.field('knowledge_id', pa.string()),
            pa.field('text', pa.string()),
            pa.field('vector', pa.list_(pa.float32(), self._embedding_dim)),
            pa.field('acl_policy_id', pa.string()),
            pa.field('page', pa.int64()),
            pa.field('metadata', pa.string()),
        ])

    def _ensure_table(self):
        if self._db.table_exists([self._table_name]):
            return self._db.open_table(self._table_name)
        return self._db.create_table(self._table_name, schema=self._schema(), mode='overwrite')

    def _ensure_indexes(self):
        try:
            from lancedb.index import FTS
            self._table.create_index('text', config=FTS())
        except Exception:
            try:
                self._table.create_fts_index('text', replace=True)
            except Exception:
                log.warning('could not create FTS index on text', exc_info=True)

    def _as_vector(self, vector: List[float]):
        try:
            import numpy as np
            return np.asarray(vector, dtype=np.float32)
        except Exception:
            return [float(x) for x in vector]

    def _to_arrow_table(self, chunks: List[Dict[str, Any]]) -> pa.Table:
        dim = self._embedding_dim
        ids, kids, texts, vecs, acls, pages, metas = [], [], [], [], [], [], []
        for c in chunks:
            emb = c.get('embedding') or []
            if len(emb) != dim:
                raise VectorStoreError(f'embedding dimension mismatch: got {len(emb)}, want {dim}')
            ids.append(str(c.get('id', '')))
            kids.append(str(c.get('knowledge_id', '')))
            texts.append(str(c.get('text', '')))
            vecs.append([float(x) for x in emb])
            acls.append(str(c.get('acl_policy_id', '')))
            pages.append(int(c.get('page', 0)))
            metas.append(json.dumps(c.get('metadata') or {}, ensure_ascii=False))
        arrays = [
            pa.array(ids, pa.string()),
            pa.array(kids, pa.string()),
            pa.array(texts, pa.string()),
            pa.array(vecs, type=pa.list_(pa.float32(), dim)),
            pa.array(acls, pa.string()),
            pa.array(pages, pa.int64()),
            pa.array(metas, pa.string()),
        ]
        return pa.Table.from_arrays(arrays, schema=self._schema())

    def upsert(self, chunks: List[Dict[str, Any]]) -> int:
        '''Insert or replace chunks (idempotent on ``id``). Returns rows written.'''
        if not chunks:
            return 0
        table = self._to_arrow_table(chunks)
        ids = [str(c.get('id', '')) for c in chunks if str(c.get('id', '')).strip()]
        if ids:
            self._table.delete(_in_clause('id', ids))
        self._table.add(table)
        return int(table.num_rows)

    def delete_by_knowledge_ids(self, knowledge_ids: List[str]) -> int:
        ids = [str(k).strip() for k in (knowledge_ids or []) if str(k).strip()]
        if not ids:
            return 0
        predicate = _in_clause('knowledge_id', ids)
        result = self._table.delete(predicate)
        count = getattr(result, 'num_deleted_rows', None)
        if count is None:
            try:
                count = self._table.count_rows(filter=predicate)
            except Exception:
                count = 0
        return int(count)

    @staticmethod
    def build_acl_filter(acl_policy_id, acl_policy_ids) -> Optional[str]:
        '''Build a LanceDB where predicate from single or list ACL filters.

        ``acl_policy_ids`` (list) and ``acl_policy_id`` (single) are unioned; an
        empty filter means no ACL restriction.
        '''
        ids: List[str] = []
        for value in acl_policy_ids or []:
            value = str(value).strip()
            if value and value not in ids:
                ids.append(value)
        if acl_policy_id is not None:
            value = str(acl_policy_id).strip()
            if value and value not in ids:
                ids.append(value)
        if not ids:
            return None
        return _in_clause('acl_policy_id', ids)

    def _apply_where(self, query, where: Optional[str]):
        if not where:
            return query
        try:
            return query.where(where, prefilter=True)
        except Exception:
            return query.where(where)

    def _query_vector(self, vector, top_k: int, where: Optional[str]):
        q = self._table.search(
            self._as_vector(vector), query_type='vector', vector_column_name='vector'
        )
        q = self._apply_where(q, where)
        return q.limit(top_k).to_list()

    def _query_fts(self, text: str, top_k: int, where: Optional[str]):
        q = self._table.search(text, query_type='fts')
        q = self._apply_where(q, where)
        return q.limit(top_k).to_list()

    def _query_hybrid(self, vector, text: str, top_k: int, where: Optional[str]):
        q = self._table.search(query_type='hybrid').text(text)
        if vector is not None:
            q = q.vector(self._as_vector(vector))
        q = self._apply_where(q, where)
        return q.limit(top_k).to_list()

    def _base_row(self, row: Dict[str, Any]) -> Dict[str, Any]:
        meta = row.get('metadata')
        if isinstance(meta, str):
            try:
                meta = json.loads(meta)
            except Exception:
                meta = {}
        elif meta is None:
            meta = {}
        return {
            'id': str(row.get('id', '')),
            'knowledge_id': str(row.get('knowledge_id', '')),
            'text': str(row.get('text', '')),
            'metadata': meta,
            'distance': None,
            'vector_score': None,
            'bm25_score': None,
            'score': 0.0,
            'retrieval_score': 0.0,
        }

    def _ingest(self, candidates, order, row, kind: str) -> Optional[str]:
        rid = row.get('id')
        if rid is None:
            return None
        rid = str(rid)
        if rid not in candidates:
            candidates[rid] = self._base_row(row)
            order.append(rid)
        entry = candidates[rid]
        if kind == 'vector':
            distance = _pick(row, '_distance')
            if distance is not None:
                distance = float(distance)
                entry['distance'] = distance
                entry['vector_score'] = 1.0 / (1.0 + distance)
        elif kind == 'fts':
            bm = _pick(row, '_score', '_relevance_score', 'score')
            if bm is not None:
                entry['bm25_score'] = float(bm)
        return rid

    def _merge(self, candidates, order, hybrid_scores, top_k: int) -> List[Dict[str, Any]]:
        vs_values = [c['vector_score'] for c in candidates.values() if c['vector_score'] is not None]
        bm_values = [c['bm25_score'] for c in candidates.values() if c['bm25_score'] is not None]
        max_vs = max(vs_values) if vs_values else None
        max_bm = max(bm_values) if bm_values else None

        out: List[Dict[str, Any]] = []
        for rid in order:
            entry = candidates[rid]
            fused = hybrid_scores.get(rid)
            vs = entry.get('vector_score')
            bm = entry.get('bm25_score')
            if fused is not None:
                score = float(fused)
            elif vs is not None and bm is not None:
                nvs = (vs / max_vs) if max_vs else 1.0
                nbm = (bm / max_bm) if max_bm else 1.0
                score = 0.5 * nvs + 0.5 * nbm
            elif vs is not None:
                score = float(vs)
            elif bm is not None:
                score = float(bm)
            else:
                score = 0.0
            entry['score'] = score
            entry['retrieval_score'] = score
            out.append(entry)
        out.sort(key=lambda item: item['score'], reverse=True)
        return out[:top_k]

    def search(
        self,
        vector: Optional[List[float]],
        text: str,
        top_k: int,
        acl_filter: Optional[str] = None,
    ) -> Tuple[List[Dict[str, Any]], int]:
        candidates: Dict[str, Dict[str, Any]] = {}
        order: List[str] = []

        has_vector = vector is not None and len(vector) == self._embedding_dim
        has_text = bool(text and str(text).strip())

        if has_vector:
            for row in self._query_vector(vector, top_k, acl_filter):
                self._ingest(candidates, order, row, 'vector')

        if has_text:
            for row in self._query_fts(str(text), top_k, acl_filter):
                self._ingest(candidates, order, row, 'fts')

        hybrid_scores: Dict[str, float] = {}
        if has_vector and has_text:
            try:
                for row in self._query_hybrid(vector, str(text), top_k, acl_filter):
                    rid = self._ingest(candidates, order, row, 'hybrid')
                    fused = _pick(row, '_relevance_score', '_score')
                    if rid and fused is not None:
                        hybrid_scores[rid] = float(fused)
            except Exception:
                log.warning('hybrid search failed; using vector/fts blend', exc_info=True)

        results = self._merge(candidates, order, hybrid_scores, top_k)
        return results, len(results)