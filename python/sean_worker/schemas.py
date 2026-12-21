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


class IndexResponse(BaseModel):
    indexed: int = 0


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
