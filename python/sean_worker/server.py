"""FastAPI application exposing Docling parsing and LanceDB retrieval.

The app is built lazily via :func:`build_app` so that ``/health`` and the
request models remain importable even when optional dependencies are missing.
"""

import logging
from typing import Optional

from fastapi import FastAPI, HTTPException

from .config import Settings, load_settings
from .parsing import ParseError, parse_document
from .schemas import (
    DeleteRequest,
    DeleteResponse,
    HealthResponse,
    IndexRequest,
    IndexResponse,
    ParseRequest,
    ParseResponse,
    SearchRequest,
    SearchResponse,
)
from .vectorstore import VectorStore, VectorStoreError

log = logging.getLogger("sean_worker")


def build_app(settings: Optional[Settings] = None) -> FastAPI:
    settings = settings or load_settings()
    app = FastAPI(title="SEAN worker", version="1.0.0", docs_url=None, redoc_url=None)

    store: Optional[VectorStore] = None
    store_error: Optional[str] = None
    try:
        store = VectorStore(settings.lancedb_path, settings.table_name, settings.embedding_dim)
    except Exception as exc:
        store_error = f"{type(exc).__name__}: {exc}"
        log.exception("vector store unavailable")

    def require_store() -> VectorStore:
        if store is None:
            raise HTTPException(
                status_code=503, detail=f"vector store unavailable: {store_error}"
            )
        return store

    @app.get("/health", response_model=HealthResponse)
    def health() -> HealthResponse:
        return HealthResponse(status="ok")

    @app.post("/parse", response_model=ParseResponse)
    def parse(req: ParseRequest) -> ParseResponse:
        try:
            return ParseResponse(**parse_document(req.path, req.content_type))
        except ParseError as exc:
            raise HTTPException(status_code=422, detail=str(exc))
        except Exception as exc:
            log.exception("parse failed")
            raise HTTPException(status_code=500, detail=f"{type(exc).__name__}: {exc}")

    @app.post("/index", response_model=IndexResponse)
    def index(req: IndexRequest) -> IndexResponse:
        require_store()
        try:
            n = store.upsert([c.model_dump() for c in req.chunks])
            return IndexResponse(indexed=n)
        except VectorStoreError as exc:
            raise HTTPException(status_code=400, detail=str(exc))
        except Exception as exc:
            log.exception("index failed")
            raise HTTPException(status_code=500, detail=f"{type(exc).__name__}: {exc}")

    @app.post("/search", response_model=SearchResponse)
    def search(req: SearchRequest) -> SearchResponse:
        require_store()
        where = VectorStore.build_acl_filter(req.acl_policy_id, req.acl_policy_ids)
        top_k = max(1, min(int(req.top_k or 10), 1000))
        try:
            results, total = store.search(req.vector, req.text, top_k, where)
            return SearchResponse(results=results, total=total)
        except Exception as exc:
            log.exception("search failed")
            raise HTTPException(status_code=500, detail=f"{type(exc).__name__}: {exc}")

    @app.post("/delete", response_model=DeleteResponse)
    def delete(req: DeleteRequest) -> DeleteResponse:
        require_store()
        try:
            n = store.delete_by_knowledge_ids(req.knowledge_ids)
            return DeleteResponse(deleted=n)
        except Exception as exc:
            log.exception("delete failed")
            raise HTTPException(status_code=500, detail=f"{type(exc).__name__}: {exc}")

    return app


def main() -> None:
    import uvicorn

    settings = load_settings()
    uvicorn.run(
        build_app(settings), host=settings.host, port=settings.port, log_level="info"
    )
