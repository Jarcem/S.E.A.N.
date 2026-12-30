"""Pydantic request/response models for the SEAN worker sidecar.

The endpoint contracts are fixed by the Go parent; these models document
them and validate the JSON on the way in and out.
"""

from typing import Any, Dict, List, Optional

from pydantic import BaseModel, Field


class HealthResponse(BaseModel):
    status: str = "ok"


class ParseRequest(BaseModel):
    path: str
    content_type: str = ""


class ParseItem(BaseModel):
    page: int = 0
    text: str = ""
    locator: Dict[str, Any] = Field(default_factory=dict)


class ParseResponse(BaseModel):
    mime: str = ""
    text: str = ""
    items: List[ParseItem] = Field(default_factory=list)
    metadata: Dict[str, Any] = Field(default_factory=dict)


class IndexChunk(BaseModel):
    id: str
    knowledge_id: str = ""
    text: str = ""
    embedding: List[float] = Field(default_factory=list)
    acl_policy_id: str = ""
    page: int = 0
    metadata: Dict[str, Any] = Field(default_factory=dict)


class IndexRequest(BaseModel):
    chunks: List[IndexChunk] = Field(default_factory=list)
    # Knowledge ids whose complete chunk set is supplied in ``chunks``; stale
    # chunks for these ids are removed in the same merge_insert commit.
    replace_knowledge_ids: Optional[List[str]] = None


class IndexResponse(BaseModel):
    # ``indexed`` keeps the old /index contract; the remaining fields are
    # additive and default to safe values for older workers/clients.
    indexed: int = 0
    version: int = 0
    replaced_knowledge_ids: List[str] = Field(default_factory=list)
    removed_chunks: int = 0


class SearchRequest(BaseModel):
    vector: Optional[List[float]] = None
    text: str = ""
    top_k: int = 10
    # Single-value ACL filter (backward compatible).
    acl_policy_id: Optional[str] = None
    # Multi-value ACL filter; combined with acl_policy_id when both given.
    acl_policy_ids: Optional[List[str]] = None


class SearchResult(BaseModel):
    id: str
    knowledge_id: str = ""
    score: float = 0.0
    distance: Optional[float] = None
    vector_score: Optional[float] = None
    bm25_score: Optional[float] = None
    retrieval_score: Optional[float] = None
    text: str = ""
    metadata: Dict[str, Any] = Field(default_factory=dict)


class SearchResponse(BaseModel):
    results: List[SearchResult] = Field(default_factory=list)
    total: int = 0


class DeleteRequest(BaseModel):
    knowledge_ids: List[str] = Field(default_factory=list)


class DeleteResponse(BaseModel):
    deleted: int = 0


class MaintainRequest(BaseModel):
    # Omitted -> the worker applies its default retention window (1h or
    # SEAN_VECTOR_CLEANUP_OLDER_THAN). Explicit 0 removes all old versions.
    cleanup_older_than_seconds: Optional[int] = Field(default=None, ge=0)
    delete_unverified: bool = False
    compact: bool = True


class MaintainResponse(BaseModel):
    job_id: str
    status: str = "running"


class MaintenanceStatus(BaseModel):
    at: str = ""
    ok: bool = False
    error: str = ""


class StatsResponse(BaseModel):
    version: int = 0
    rows: int = 0
    deleted_rows: int = 0
    fragments: int = 0
    small_fragments: int = 0
    total_bytes: int = 0
    indices: List[str] = Field(default_factory=list)
    fts_ready: bool = False
    embedding_dim: int = 0
    schema_version: int = 0
    fts_config_version: int = 0
    last_maintenance: MaintenanceStatus = Field(default_factory=MaintenanceStatus)
    maintenance_job_id: str = ""
    maintenance_job_status: str = ""
    maintenance_job_started_at: str = ""
    error: str = ""
