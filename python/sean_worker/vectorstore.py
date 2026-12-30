'''LanceDB-backed vector store with full-text and hybrid retrieval.

Chunks are persisted to a single table ``chunks`` with a fixed-size float32
``vector`` column plus a full-text index on ``text``. Retrieval runs up to
three LanceDB queries and merges them per id so each result carries:

* ``vector_score``   - similarity derived from the pure vector query (L2 distance),
* ``bm25_score``     - the pure full-text query score,
* ``score``          - the fused hybrid relevance score (or a normalized
  vector/BM25 blend when hybrid is unavailable),
* ``retrieval_score``- alias of ``score`` for the Go SNN activation layer.

Writes go through a process-local ``threading.Lock`` and a single
``merge_insert('id')`` commit so one ``/index`` request adds one version. A
non-empty ``replace_knowledge_ids`` list folds deletion of stale chunks for
those knowledge ids into the same commit. ``/maintain`` and the offline CLI
share :meth:`VectorStore.maintain`, which serialises with writes and calls
``table.optimize(cleanup_older_than=..., delete_unverified=...)`` (the only
LanceDB 0.42.1 API that cleans versions and compacts fragments without the
optional ``pylance`` package).

LanceDB is imported lazily so ``/health`` and ``/parse`` keep working when it
is missing; index/search/delete then return HTTP 503.
'''

import datetime
import json
import logging
import math
import os
import threading
import time
import uuid
from contextlib import contextmanager
from typing import Any, Dict, List, Optional, Tuple

import pyarrow as pa

log = logging.getLogger('sean_worker.vectorstore')

# Bump SCHEMA_VERSION when the chunk table schema/column contract changes and
# FTS_CONFIG_VERSION when the FTS tokenizer/config changes. The worker records
# both in ``sean_worker_meta.json`` so a restart with a new config explicitly
# rebuilds the affected indexes once; an unchanged restart writes nothing.
SCHEMA_VERSION = 1
FTS_CONFIG_VERSION = 1
META_FILENAME = 'sean_worker_meta.json'
DEFAULT_LOCK_TIMEOUT_SECONDS = 30.0
DEFAULT_CLEANUP_OLDER_THAN_SECONDS = 3600


class VectorStoreError(RuntimeError):
    pass


class VectorStoreBusy(VectorStoreError):
    '''Raised when the write lock cannot be acquired within its timeout.'''


class UpsertResult(dict):
    '''Result of an upsert, usable both as a dict and via attributes.'''

    def __init__(
        self,
        indexed: int,
        version: int,
        replaced_knowledge_ids: Optional[List[str]] = None,
        removed_chunks: int = 0,
    ):
        super().__init__(
            indexed=int(indexed),
            version=int(version),
            replaced_knowledge_ids=list(replaced_knowledge_ids or []),
            removed_chunks=int(removed_chunks),
        )

    @property
    def indexed(self) -> int:
        return int(self['indexed'])

    @property
    def version(self) -> int:
        return int(self['version'])

    @property
    def replaced_knowledge_ids(self) -> List[str]:
        return list(self['replaced_knowledge_ids'])

    @property
    def removed_chunks(self) -> int:
        return int(self['removed_chunks'])


def _pick(row: Dict[str, Any], *names: str) -> Any:
    for name in names:
        if name in row and row[name] is not None:
            return row[name]
    return None


def _in_clause(column: str, values: List[str]) -> str:
    q = chr(39)
    quoted = ', '.join(q + str(v).replace(q, q + q) + q for v in values)
    return f'{column} IN ({quoted})'


def _utc_now() -> str:
    return (
        datetime.datetime.now(datetime.timezone.utc)
        .isoformat(timespec='milliseconds')
        .replace('+00:00', 'Z')
    )


def _normalize_knowledge_ids(values: Optional[List[str]]) -> List[str]:
    out: List[str] = []
    for value in values or []:
        if value is None:
            continue
        text = str(value).strip()
        if text and text not in out:
            out.append(text)
    return out


def _parse_older_than_env(raw: Optional[str]) -> Optional[int]:
    '''Parse ``SEAN_VECTOR_CLEANUP_OLDER_THAN`` (integer seconds or duration).'''
    if raw is None:
        return None
    text = str(raw).strip()
    if not text:
        return None
    try:
        n = int(text)
        return n if n >= 0 else None
    except ValueError:
        pass
    units = {'s': 1, 'm': 60, 'h': 3600, 'd': 86400}
    try:
        suffix = text[-1].lower()
        if suffix in units:
            value = float(text[:-1])
            if value >= 0 and math.isfinite(value):
                return int(value * units[suffix])
    except (ValueError, IndexError):
        pass
    return None


def default_cleanup_older_than_seconds() -> int:
    env = _parse_older_than_env(os.environ.get('SEAN_VECTOR_CLEANUP_OLDER_THAN'))
    if env is not None:
        return env
    return DEFAULT_CLEANUP_OLDER_THAN_SECONDS


def detect_embedding_dim(db_path: str, table_name: str = 'chunks') -> Optional[int]:
    '''Return the vector dimension of an existing table, or ``None`` if absent.

    Used by the offline maintenance CLI so it can open an existing store
    without the caller having to repeat ``EMBEDDING_DIM``.
    '''
    try:
        import lancedb
    except Exception as exc:
        raise VectorStoreError('lancedb is not installed') from exc
    if not db_path or not os.path.isdir(db_path):
        return None
    try:
        db = lancedb.connect(db_path)
        if not db.table_exists([table_name]):
            return None
        table = db.open_table(table_name)
        schema = table.schema
        field = schema.field('vector') if 'vector' in schema.names else None
        if field is None:
            return None
        list_size = getattr(field.type, 'list_size', None)
        if list_size:
            return int(list_size)
        return None
    except Exception as exc:
        raise VectorStoreError(f'could not inspect LanceDB table {table_name!r}: {exc}') from exc


class VectorStore:
    def __init__(
        self,
        db_path: str,
        table_name: str,
        embedding_dim: int,
        lock_timeout: float = DEFAULT_LOCK_TIMEOUT_SECONDS,
        ensure_indexes: bool = True,
    ):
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
        try:
            self._lock_timeout = float(lock_timeout)
        except (TypeError, ValueError):
            self._lock_timeout = DEFAULT_LOCK_TIMEOUT_SECONDS
        if self._lock_timeout <= 0:
            self._lock_timeout = DEFAULT_LOCK_TIMEOUT_SECONDS
        os.makedirs(db_path, exist_ok=True)
        self._write_lock = threading.Lock()
        self._meta_mu = threading.Lock()
        self._maint_mu = threading.Lock()
        self._maint_job: Optional[Dict[str, Any]] = None
        self._cached_total_bytes = 0
        self._db = lancedb.connect(db_path)
        self._table = self._ensure_table()
        self._validate_table_schema()
        self._meta = self._read_meta()
        self._last_maintenance = self._load_last_maintenance(self._meta)
        if ensure_indexes:
            self.ensure_indexes()

    # ------------------------------------------------------------------
    # Schema / metadata helpers
    # ------------------------------------------------------------------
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

    def _validate_table_schema(self):
        try:
            schema = self._table.schema
            names = list(schema.names)
        except Exception as exc:
            raise VectorStoreError(f'could not read LanceDB table schema: {exc}') from exc
        missing = [name for name in ('id', 'knowledge_id', 'text', 'vector', 'acl_policy_id', 'page', 'metadata') if name not in names]
        if missing:
            raise VectorStoreError(
                'LanceDB table schema is missing columns ' + ', '.join(missing)
                + '; run the offline index rebuild before starting the worker'
            )
        vec_field = schema.field('vector')
        list_size = getattr(vec_field.type, 'list_size', None)
        if list_size is not None and int(list_size) != self._embedding_dim:
            raise VectorStoreError(
                f'embedding dimension changed: table has {int(list_size)}, configured {self._embedding_dim}; '
                'run the offline index rebuild before starting the worker'
            )

    @property
    def _meta_path(self) -> str:
        return os.path.join(self._db_path, META_FILENAME)

    def _read_meta(self) -> Dict[str, Any]:
        try:
            with open(self._meta_path, 'r', encoding='utf-8') as fh:
                data = json.load(fh)
            if isinstance(data, dict):
                return data
        except FileNotFoundError:
            return {}
        except Exception:
            log.warning('could not read worker metadata at %s', self._meta_path, exc_info=True)
        return {}

    def _write_meta(self, meta: Dict[str, Any]):
        path = self._meta_path
        tmp = f'{path}.tmp.{os.getpid()}.{threading.get_ident()}'
        with open(tmp, 'w', encoding='utf-8') as fh:
            json.dump(meta, fh, ensure_ascii=False, sort_keys=True, indent=2)
            fh.write('\n')
        os.replace(tmp, path)

    @staticmethod
    def _as_int(value: Any, default: int = -1) -> int:
        try:
            return int(value)
        except (TypeError, ValueError):
            return default

    def _meta_schema_matches(self, meta: Dict[str, Any]) -> bool:
        if not meta:
            return False
        return (
            meta.get('table_name') == self._table_name
            and self._as_int(meta.get('schema_version')) == SCHEMA_VERSION
            and self._as_int(meta.get('embedding_dim')) == self._embedding_dim
        )

    def _meta_matches(self, meta: Dict[str, Any]) -> bool:
        return (
            self._meta_schema_matches(meta)
            and self._as_int(meta.get('fts_config_version')) == FTS_CONFIG_VERSION
        )

    def _load_last_maintenance(self, meta: Dict[str, Any]) -> Dict[str, Any]:
        raw = meta.get('last_maintenance') if isinstance(meta, dict) else None
        if isinstance(raw, dict):
            return {
                'at': str(raw.get('at') or ''),
                'ok': bool(raw.get('ok', False)),
                'error': str(raw.get('error') or ''),
            }
        return {'at': '', 'ok': False, 'error': ''}

    def _build_meta_locked(self) -> Dict[str, Any]:
        with self._meta_mu:
            lm = dict(self._last_maintenance)
        return {
            'table_name': self._table_name,
            'schema_version': SCHEMA_VERSION,
            'embedding_dim': self._embedding_dim,
            'fts_config_version': FTS_CONFIG_VERSION,
            'last_maintenance': lm,
        }

    def _persist_meta_locked(self, force: bool = False):
        meta = self._build_meta_locked()
        with self._meta_mu:
            old = self._meta
        if not force and old == meta:
            return
        try:
            self._write_meta(meta)
            with self._meta_mu:
                self._meta = meta
        except Exception:
            log.warning('could not write worker metadata at %s', self._meta_path, exc_info=True)

    def _record_last_maintenance(self, ok: bool, error: str):
        with self._meta_mu:
            self._last_maintenance = {'at': _utc_now(), 'ok': bool(ok), 'error': str(error or '')}
        self._persist_meta_locked(force=True)

    # ------------------------------------------------------------------
    # Write lock
    # ------------------------------------------------------------------
    @contextmanager
    def _locked(self):
        acquired = self._write_lock.acquire(timeout=self._lock_timeout)
        if not acquired:
            raise VectorStoreBusy(
                f'write lock timeout after {self._lock_timeout:g}s; retry later'
            )
        try:
            yield
        finally:
            self._write_lock.release()

    # ------------------------------------------------------------------
    # Index management
    # ------------------------------------------------------------------
    def _index_infos(self) -> List[Dict[str, Any]]:
        try:
            infos: List[Dict[str, Any]] = []
            for idx in self._table.list_indices():
                columns = list(getattr(idx, 'columns', None) or [])
                infos.append({
                    'name': str(getattr(idx, 'name', '') or ''),
                    'type': str(getattr(idx, 'index_type', '') or ''),
                    'columns': columns,
                })
            return infos
        except Exception:
            log.warning('could not list LanceDB indexes', exc_info=True)
            return []

    @staticmethod
    def _fts_ready_from(infos: List[Dict[str, Any]]) -> bool:
        return any(info['type'] == 'FTS' and 'text' in info['columns'] for info in infos)

    def _ensure_fts_locked(self, rebuild: bool) -> bool:
        try:
            from lancedb.index import FTS
        except Exception as exc:
            log.warning('FTS index config unavailable: %s', exc)
            return False
        existing = [
            info for info in self._index_infos()
            if info['type'] == 'FTS' and 'text' in info['columns']
        ]
        if not rebuild and existing:
            return True
        if rebuild:
            for info in existing:
                try:
                    self._table.drop_index(info['name'])
                except Exception:
                    log.warning('could not drop FTS index %s; falling back to replace', info['name'])
            remaining = [
                info for info in self._index_infos()
                if info['type'] == 'FTS' and 'text' in info['columns']
            ]
            try:
                if remaining:
                    # Deletion failed: replace rebuilds the index in place.
                    self._table.create_index('text', config=FTS(), replace=True)
                else:
                    self._table.create_index('text', config=FTS(), exist_ok=True)
                return True
            except Exception:
                log.warning('explicit FTS rebuild failed; retrying with replace', exc_info=True)
                try:
                    self._table.create_index('text', config=FTS(), replace=True)
                    return True
                except Exception:
                    log.warning('could not rebuild FTS index on text', exc_info=True)
                    return False
        # Not rebuilding: create only when missing, never rewrite an existing index.
        try:
            self._table.create_index('text', config=FTS(), exist_ok=True)
            return True
        except Exception:
            log.warning('could not create FTS index on text; retrying with replace', exc_info=True)
            for info in existing:
                try:
                    self._table.drop_index(info['name'])
                except Exception:
                    pass
            try:
                self._table.create_index('text', config=FTS(), replace=True)
                return True
            except Exception:
                log.warning('could not create FTS index on text', exc_info=True)
                return False

    def _ensure_scalar_indexes_locked(self, rebuild: bool):
        try:
            from lancedb.index import Bitmap, BTree
        except Exception as exc:
            log.warning('scalar index configs unavailable: %s', exc)
            return
        try:
            column_names = list(self._table.schema.names)
        except Exception:
            column_names = []
        desired = [
            ('id', 'BTree', 'id_idx', BTree),
            ('knowledge_id', 'Bitmap', 'knowledge_id_idx', Bitmap),
            ('acl_policy_id', 'Bitmap', 'acl_policy_id_idx', Bitmap),
        ]
        infos = self._index_infos()
        for column, itype, name, cfg_factory in desired:
            if column_names and column not in column_names:
                continue
            matching = [info for info in infos if column in info['columns']]
            if not rebuild and len(matching) == 1 and matching[0]['type'] == itype and matching[0]['columns'] == [column]:
                continue
            if not rebuild and not matching:
                # Create missing index below.
                pass
            for info in matching:
                try:
                    self._table.drop_index(info['name'])
                except Exception:
                    log.warning('could not drop index %s on %s', info['name'], column)
            try:
                self._table.create_index(column, config=cfg_factory(), name=name, exist_ok=True)
            except Exception:
                log.warning('could not create %s index on %s', itype, column, exc_info=True)
            infos = self._index_infos()

    def _ensure_indexes_locked(self) -> bool:
        meta = self._meta if isinstance(self._meta, dict) else {}
        # Schema/table-name changes rebuild both FTS and scalar indexes; an
        # FTS-config-only change rebuilds just the FTS index. A matching meta
        # only creates what is missing (no rewrite of healthy indexes).
        schema_ok = self._meta_schema_matches(meta)
        fts_rebuild = not self._meta_matches(meta)
        fts_ok = self._ensure_fts_locked(rebuild=fts_rebuild)
        self._ensure_scalar_indexes_locked(rebuild=not schema_ok)
        fts_ready = self._fts_ready_from(self._index_infos())
        if fts_ok or fts_ready:
            # Only advance metadata once FTS is actually usable; otherwise the
            # next startup retries the rebuild instead of silently skipping it.
            self._persist_meta_locked()
        return fts_ready

    def ensure_indexes(self) -> bool:
        '''Create/rebuild indexes as needed. Returns whether FTS is ready.'''
        with self._locked():
            return self._ensure_indexes_locked()

    # ------------------------------------------------------------------
    # Writes
    # ------------------------------------------------------------------
    def _as_vector(self, vector: List[float]):
        try:
            import numpy as np
            return np.asarray(vector, dtype=np.float32)
        except Exception:
            return [float(x) for x in vector]

    def _to_arrow_table(self, chunks: List[Dict[str, Any]]) -> pa.Table:
        dim = self._embedding_dim
        ids, kids, texts, vecs, acls, pages, metas = [], [], [], [], [], [], []
        seen_ids = set()
        for index, chunk in enumerate(chunks if chunks is not None else []):
            if not isinstance(chunk, dict):
                raise VectorStoreError(f'chunk[{index}] must be an object')
            raw_id = chunk.get('id')
            if raw_id is None or not str(raw_id).strip():
                raise VectorStoreError(f'chunk[{index}] is missing required field id')
            cid = str(raw_id)
            if cid in seen_ids:
                raise VectorStoreError(f'duplicate chunk id in one index request: {cid}')
            seen_ids.add(cid)
            raw_kid = chunk.get('knowledge_id')
            if raw_kid is None or not str(raw_kid).strip():
                raise VectorStoreError(f'chunk[{index}] ({cid}) is missing required field knowledge_id')
            kid = str(raw_kid)
            emb = chunk.get('embedding')
            if emb is None or isinstance(emb, (str, bytes, dict)):
                raise VectorStoreError(f'chunk {cid} has invalid embedding')
            try:
                emb_list = list(emb)
            except TypeError as exc:
                raise VectorStoreError(f'chunk {cid} has invalid embedding') from exc
            if len(emb_list) != dim:
                raise VectorStoreError(
                    f'embedding dimension mismatch for chunk {cid}: got {len(emb_list)}, want {dim}'
                )
            vec: List[float] = []
            for value in emb_list:
                if isinstance(value, bool):
                    raise VectorStoreError(f'chunk {cid} has non-numeric embedding value')
                try:
                    number = float(value)
                except (TypeError, ValueError) as exc:
                    raise VectorStoreError(f'chunk {cid} has non-numeric embedding value') from exc
                if not math.isfinite(number):
                    raise VectorStoreError(f'chunk {cid} has non-finite embedding value')
                vec.append(number)
            raw_text = chunk.get('text', '')
            text = '' if raw_text is None else str(raw_text)
            raw_acl = chunk.get('acl_policy_id', '')
            acl = '' if raw_acl is None else str(raw_acl)
            raw_page = chunk.get('page', 0)
            if raw_page is None:
                raw_page = 0
            if isinstance(raw_page, bool):
                raise VectorStoreError(f'chunk {cid} has invalid page value')
            try:
                page = int(raw_page)
            except (TypeError, ValueError) as exc:
                raise VectorStoreError(f'chunk {cid} has invalid page value') from exc
            meta = chunk.get('metadata')
            if meta is None:
                meta = {}
            try:
                meta_json = json.dumps(meta, ensure_ascii=False)
            except (TypeError, ValueError) as exc:
                raise VectorStoreError(f'chunk {cid} has non-serializable metadata') from exc
            ids.append(cid)
            kids.append(kid)
            texts.append(text)
            vecs.append(vec)
            acls.append(acl)
            pages.append(page)
            metas.append(meta_json)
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

    def upsert(
        self,
        chunks: List[Dict[str, Any]],
        replace_knowledge_ids: Optional[List[str]] = None,
    ) -> UpsertResult:
        '''Insert/update chunks in one merge_insert commit.

        ``replace_knowledge_ids`` deletes rows belonging to those knowledge ids
        whose chunk ids are not present in ``chunks`` in the same commit. Only
        callers that own the complete chunk set of a knowledge item may pass it.
        Returns ``{indexed, version, replaced_knowledge_ids, removed_chunks}``.
        '''
        replace_kids = _normalize_knowledge_ids(replace_knowledge_ids)
        # Validate/build the Arrow table before taking the lock or writing:
        # invalid input must not bump the table version.
        table = self._to_arrow_table(chunks if chunks is not None else [])
        if table.num_rows == 0 and not replace_kids:
            return UpsertResult(0, int(self._table.version), [], 0)
        predicate = _in_clause('knowledge_id', replace_kids) if replace_kids else None
        with self._locked():
            builder = (
                self._table.merge_insert('id')
                .when_matched_update_all()
                .when_not_matched_insert_all()
            )
            if predicate:
                builder = builder.when_not_matched_by_source_delete(predicate)
            try:
                merge_result = builder.execute(table)
            except VectorStoreError:
                raise
            except Exception as exc:
                raise VectorStoreError(f'merge insert failed: {exc}') from exc
            version = getattr(merge_result, 'version', None)
            if version is None:
                version = self._table.version
            removed = 0
            if predicate:
                try:
                    removed = int(getattr(merge_result, 'num_deleted_rows', 0) or 0)
                except (TypeError, ValueError):
                    removed = 0
            return UpsertResult(
                indexed=int(table.num_rows),
                version=int(version),
                replaced_knowledge_ids=replace_kids,
                removed_chunks=removed,
            )

    def delete_by_knowledge_ids(self, knowledge_ids: List[str]) -> int:
        ids = _normalize_knowledge_ids(knowledge_ids)
        if not ids:
            # Empty delete is a no-op: it must not create a new table version.
            return 0
        predicate = _in_clause('knowledge_id', ids)
        with self._locked():
            try:
                result = self._table.delete(predicate)
            except Exception as exc:
                raise VectorStoreError(f'delete failed: {exc}') from exc
            count = getattr(result, 'num_deleted_rows', None)
            if count is None:
                try:
                    count = self._table.count_rows(filter=predicate)
                except Exception:
                    count = 0
            return int(count)

    # ------------------------------------------------------------------
    # Maintenance / stats
    # ------------------------------------------------------------------
    def stats(self) -> Dict[str, Any]:
        '''Return table/index statistics without recursively scanning files.'''
        version = 0
        rows = 0
        deleted_rows = 0
        fragments = 0
        small_fragments = 0
        total_bytes = self._cached_total_bytes
        error = ''
        try:
            version = int(self._table.version)
            raw = self._table.stats() or {}
            rows = int(raw.get('num_rows', 0) or 0)
            deleted_rows = int(raw.get('num_deleted_rows', 0) or 0)
            frag = raw.get('fragment_stats') or {}
            fragments = int(frag.get('num_fragments', 0) or 0)
            small_fragments = int(frag.get('num_small_fragments', 0) or 0)
            total_bytes = int(raw.get('total_bytes', 0) or 0)
            self._cached_total_bytes = total_bytes
        except Exception as exc:
            error = f'{type(exc).__name__}: {exc}'
            log.warning('could not read table stats', exc_info=True)
            try:
                version = int(self._table.version)
            except Exception:
                pass
        infos = self._index_infos()
        with self._meta_mu:
            last_maintenance = dict(self._last_maintenance)
        with self._maint_mu:
            maint_job = dict(self._maint_job) if self._maint_job else {}
        return {
            'version': version,
            'rows': rows,
            'deleted_rows': deleted_rows,
            'fragments': fragments,
            'small_fragments': small_fragments,
            'total_bytes': total_bytes,
            'indices': sorted(info['name'] for info in infos if info['name']),
            'fts_ready': self._fts_ready_from(infos),
            'embedding_dim': self._embedding_dim,
            'schema_version': SCHEMA_VERSION,
            'fts_config_version': FTS_CONFIG_VERSION,
            'last_maintenance': last_maintenance,
            # The currently/last-known maintenance job is process-local. The Go
            # service uses these fields to tell a still-running job it must
            # resume apart from a stale persisted job id after a worker restart.
            'maintenance_job_id': str(maint_job.get('job_id', '') or ''),
            'maintenance_job_status': str(maint_job.get('status', '') or ''),
            'maintenance_job_started_at': str(maint_job.get('started_at', '') or ''),
            'error': error,
        }

    def maintain(
        self,
        cleanup_older_than_seconds: Optional[int] = None,
        delete_unverified: bool = False,
        compact: bool = True,
    ) -> Dict[str, Any]:
        '''Compact fragments and optionally remove old versions/unverified files.

        ``cleanup_older_than_seconds=None`` keeps the full version history and
        only compacts. An explicit ``0`` removes every version except the
        latest and is intended for offline/stop-write maintenance windows.
        LanceDB 0.42.1 has no standalone version-cleanup API, so any cleanup
        also compacts; the result reports ``compacted`` accordingly.
        '''
        cleanup: Optional[int] = None
        if cleanup_older_than_seconds is not None:
            if isinstance(cleanup_older_than_seconds, bool):
                raise VectorStoreError('cleanup_older_than_seconds must be an integer')
            try:
                cleanup = int(cleanup_older_than_seconds)
            except (TypeError, ValueError) as exc:
                raise VectorStoreError('cleanup_older_than_seconds must be an integer') from exc
            if cleanup < 0:
                raise VectorStoreError('cleanup_older_than_seconds must be >= 0')
        perform = bool(compact or delete_unverified or cleanup is not None)
        started = time.monotonic()
        if not perform:
            return {
                'ok': True,
                'compacted': False,
                'cleanup_older_than_seconds': None,
                'delete_unverified': False,
                'duration_ms': 0,
                'stats': self.stats(),
            }
        if cleanup == 0:
            log.warning(
                'maintenance cleanup_older_than_seconds=0 removes all LanceDB versions except the latest; '
                'use only during a stop-write maintenance window'
            )
        cleanup_delta = (
            datetime.timedelta(seconds=cleanup) if cleanup is not None else None
        )
        try:
            with self._locked():
                try:
                    # optimize() compacts fragments and (when cleanup_older_than
                    # is given) removes old versions. delete_unverified only
                    # applies while holding the write lock (single-writer safety).
                    self._table.optimize(
                        cleanup_older_than=cleanup_delta,
                        delete_unverified=bool(delete_unverified),
                    )
                    if cleanup == 0:
                        # Full cleanup: a second optimize pass removes index
                        # directories orphaned by the first pass without
                        # creating a new table version. Production maintenance
                        # uses a retention window and does not take this path.
                        self._table.optimize(
                            cleanup_older_than=datetime.timedelta(seconds=0),
                            delete_unverified=bool(delete_unverified),
                        )
                except Exception as exc:
                    message = f'{type(exc).__name__}: {exc}'
                    self._record_last_maintenance(False, message)
                    raise VectorStoreError(f'maintenance failed: {message}') from exc
        except VectorStoreBusy as exc:
            # Could not take the write lock in time: record the failure so /stats
            # and the Go maintenance job observe it instead of hanging silently.
            self._record_last_maintenance(False, str(exc))
            raise
        self._record_last_maintenance(True, '')
        stats = self.stats()
        return {
            'ok': True,
            'compacted': True,
            'cleanup_older_than_seconds': cleanup,
            'delete_unverified': bool(delete_unverified),
            'duration_ms': int((time.monotonic() - started) * 1000),
            'stats': stats,
        }

    def _maintenance_worker(self, job_id: str, cleanup: int, delete_unverified: bool, compact: bool):
        ok = False
        error = ''
        try:
            self.maintain(
                cleanup_older_than_seconds=cleanup,
                delete_unverified=delete_unverified,
                compact=compact,
            )
            ok = True
        except Exception as exc:
            error = str(exc) or type(exc).__name__
            log.warning('background maintenance job %s failed: %s', job_id, error)
        finally:
            finished = _utc_now()
            with self._maint_mu:
                job = self._maint_job
                if job and job.get('job_id') == job_id:
                    job['status'] = 'ok' if ok else 'failed'
                    job['finished_at'] = finished
                    job['error'] = error

    def start_maintenance(
        self,
        cleanup_older_than_seconds: Optional[int] = None,
        delete_unverified: bool = False,
        compact: bool = True,
    ) -> Dict[str, Any]:
        '''Start a single-flight background maintenance job and return its id.'''
        if cleanup_older_than_seconds is None:
            cleanup = default_cleanup_older_than_seconds()
        else:
            if isinstance(cleanup_older_than_seconds, bool):
                raise VectorStoreError('cleanup_older_than_seconds must be an integer')
            try:
                cleanup = int(cleanup_older_than_seconds)
            except (TypeError, ValueError) as exc:
                raise VectorStoreError('cleanup_older_than_seconds must be an integer') from exc
            if cleanup < 0:
                raise VectorStoreError('cleanup_older_than_seconds must be >= 0')
        with self._maint_mu:
            job = self._maint_job
            if job and job.get('status') == 'running':
                return {'job_id': job['job_id'], 'status': 'running'}
            job_id = 'mnt-' + uuid.uuid4().hex[:16]
            self._maint_job = {
                'job_id': job_id,
                'status': 'running',
                'started_at': _utc_now(),
                'finished_at': '',
                'error': '',
                'cleanup_older_than_seconds': cleanup,
                'delete_unverified': bool(delete_unverified),
                'compact': bool(compact),
            }
            thread = threading.Thread(
                target=self._maintenance_worker,
                args=(job_id, cleanup, bool(delete_unverified), bool(compact)),
                daemon=True,
                name='sean-vector-maintenance',
            )
            thread.start()
            return {'job_id': job_id, 'status': 'running'}

    def maintenance_job(self) -> Optional[Dict[str, Any]]:
        '''Return a copy of the latest maintenance job state (if any).'''
        with self._maint_mu:
            return dict(self._maint_job) if self._maint_job else None

    # ------------------------------------------------------------------
    # Search
    # ------------------------------------------------------------------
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
