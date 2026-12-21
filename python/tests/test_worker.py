"""Pytest smoke tests for the SEAN worker.

Run from the repo root with:

    python -m pytest python/tests -q

Requires pytest, httpx, lancedb and pyarrow (see the dev install note in
requirements.txt usage). Parse is exercised against a fake docling module.
"""

import os

import pytest
from fastapi.testclient import TestClient

from sean_worker.config import Settings
from sean_worker.server import build_app

from fake_docling import install_fake_docling


DIM = 8


def vec(*values):
    """Build a length-8 float vector from the given seed values."""
    v = [0.0] * DIM
    for i, x in enumerate(values):
        v[i % DIM] = float(x)
    return v


@pytest.fixture()
def client(tmp_path):
    settings = Settings(
        host="127.0.0.1",
        port=8765,
        data_dir=str(tmp_path / "data"),
        lancedb_path=str(tmp_path / "lancedb"),
        embedding_dim=DIM,
        table_name="chunks",
    )
    app = build_app(settings)
    with TestClient(app) as c:
        yield c


def _chunk(cid, kid, text, emb, acl, page=0, meta=None):
    return {
        "id": cid,
        "knowledge_id": kid,
        "text": text,
        "embedding": emb,
        "acl_policy_id": acl,
        "page": page,
        "metadata": meta or {},
    }


def test_health(client):
    r = client.get("/health")
    assert r.status_code == 200
    assert r.json() == {"status": "ok"}


def test_parse(client, tmp_path):
    install_fake_docling()
    src = tmp_path / "sample.pdf"
    src.write_text("not used by fake", encoding="utf-8")
    r = client.post("/parse", json={"path": str(src), "content_type": "application/pdf"})
    assert r.status_code == 200, r.text
    body = r.json()
    assert body["mime"] == "application/pdf"
    assert "hello world" in body["text"]
    assert len(body["items"]) == 2
    assert body["items"][0]["page"] == 1
    assert body["items"][0]["locator"]["page"] == 1


def test_parse_missing_file(client):
    r = client.post("/parse", json={"path": "Z:/does/not/exist.pdf", "content_type": ""})
    assert r.status_code == 422


def _index_fixture(client):
    v1 = vec(1.0, 0.0, 0.0)
    v2 = vec(0.0, 1.0, 0.0)
    v3 = vec(0.0, 0.0, 1.0)
    chunks = [
        _chunk("c1", "k1", "alpha beta gamma", v1, "p1", meta={"m": 1}),
        _chunk("c2", "k2", "delta epsilon zeta", v2, "p2", meta={"m": 2}),
        _chunk("c3", "k3", "eta theta iota", v3, "p1", meta={"m": 3}),
    ]
    r = client.post("/index", json={"chunks": chunks})
    assert r.status_code == 200, r.text
    assert r.json()["indexed"] == 3
    return v1


def test_index_search_hybrid(client):
    v1 = _index_fixture(client)
    r = client.post("/search", json={"vector": v1, "text": "alpha", "top_k": 3})
    assert r.status_code == 200, r.text
    body = r.json()
    assert body["total"] == len(body["results"]) >= 1
    top = body["results"][0]
    assert top["id"] == "c1"
    # hybrid path yields all three score signals
    assert top["score"] is not None
    assert top["retrieval_score"] is not None
    assert top["vector_score"] is not None
    assert top["bm25_score"] is not None
    assert top["distance"] is not None
    assert top["metadata"] == {"m": 1}


def test_search_acl_filters(client):
    v1 = _index_fixture(client)
    # single-value filter (backward compatible)
    r = client.post("/search", json={"vector": v1, "text": "a", "top_k": 10, "acl_policy_id": "p2"})
    body = r.json()
    assert body["results"], body
    assert all(res["id"] == "c2" for res in body["results"])
    # list filter returns union of allowed ACL domains
    r2 = client.post(
        "/search",
        json={"vector": v1, "text": "a", "top_k": 10, "acl_policy_ids": ["p1", "p2"]},
    )
    body2 = r2.json()
    ids = {res["id"] for res in body2["results"]}
    assert ids == {"c1", "c2", "c3"}, ids
    # no filter -> no restriction
    r3 = client.post("/search", json={"vector": v1, "text": "a", "top_k": 10})
    assert len(r3.json()["results"]) == 3


def test_delete(client):
    _index_fixture(client)
    r = client.post("/delete", json={"knowledge_ids": ["k1", "k3"]})
    assert r.status_code == 200, r.text
    assert r.json()["deleted"] == 2
    r2 = client.post("/search", json={"text": "delta", "top_k": 10})
    remaining = {res["id"] for res in r2.json()["results"]}
    assert remaining == {"c2"}, remaining
