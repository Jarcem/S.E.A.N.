"""Standalone smoke test (no pytest required).

Run from the repo root:

    python python/tests/smoke_test.py

Exercises parse (against a fake docling module), and LanceDB table
creation / write / hybrid search / ACL filtering / delete. Exits non-zero on
any failure.
"""

import os
import sys
import tempfile

HERE = os.path.dirname(os.path.abspath(__file__))
PYTHON_DIR = os.path.dirname(HERE)
if PYTHON_DIR not in sys.path:
    sys.path.insert(0, PYTHON_DIR)
if HERE not in sys.path:
    sys.path.insert(0, HERE)

from fake_docling import install_fake_docling

DIM = 8
failures = []


def check(name, condition, detail=""):
    status = "PASS" if condition else "FAIL"
    print(f"[{status}] {name}" + (f"  {detail}" if detail and not condition else ""))
    if not condition:
        failures.append(name)


def vec(*values):
    v = [0.0] * DIM
    for i, x in enumerate(values):
        v[i % DIM] = float(x)
    return v


def test_parse():
    install_fake_docling()
    from sean_worker.parsing import parse_document

    fd, path = tempfile.mkstemp(suffix=".pdf")
    os.close(fd)
    with open(path, "w", encoding="utf-8") as f:
        f.write("x")
    try:
        out = parse_document(path, "application/pdf")
        check("parse.mime", out["mime"] == "application/pdf", out["mime"])
        check("parse.text", "hello world" in out["text"], out["text"][:60])
        check("parse.items", len(out["items"]) == 2, str(len(out["items"])))
        check("parse.locator", out["items"][0]["locator"]["page"] == 1)
    finally:
        os.unlink(path)


def test_store():
    from sean_worker.vectorstore import VectorStore

    root = tempfile.mkdtemp(prefix="sean-smoke-")
    try:
        store = VectorStore(os.path.join(root, "lancedb"), "chunks", DIM)
        v1, v2, v3 = vec(1, 0, 0), vec(0, 1, 0), vec(0, 0, 1)
        chunks = [
            {"id": "c1", "knowledge_id": "k1", "text": "alpha beta gamma",
             "embedding": v1, "acl_policy_id": "p1", "page": 0, "metadata": {"m": 1}},
            {"id": "c2", "knowledge_id": "k2", "text": "delta epsilon zeta",
             "embedding": v2, "acl_policy_id": "p2", "page": 1, "metadata": {"m": 2}},
            {"id": "c3", "knowledge_id": "k3", "text": "eta theta iota",
             "embedding": v3, "acl_policy_id": "p1", "page": 2, "metadata": {"m": 3}},
        ]
        n = store.upsert(chunks)
        check("store.upsert", n == 3, str(n))

        results, total = store.search(v1, "alpha", 3)
        check("store.search.total", total >= 1, str(total))
        top = results[0] if results else {}
        check("store.search.top_id", top.get("id") == "c1", str(top.get("id")))
        check("store.search.vector_score", top.get("vector_score") is not None)
        check("store.search.bm25_score", top.get("bm25_score") is not None)
        check("store.search.retrieval_score", top.get("retrieval_score") is not None)
        print("    top result:", {k: top.get(k) for k in ("id", "score", "vector_score", "bm25_score")})

        where = VectorStore.build_acl_filter("p2", None)
        r2, _ = store.search(v1, "a", 10, where)
        check("store.acl_single", [x["id"] for x in r2] == ["c2"], str([x["id"] for x in r2]))

        where2 = VectorStore.build_acl_filter(None, ["p1", "p2"])
        r3, _ = store.search(v1, "a", 10, where2)
        check("store.acl_list", {x["id"] for x in r3} == {"c1", "c2", "c3"})

        deleted = store.delete_by_knowledge_ids(["k1", "k3"])
        check("store.delete", deleted == 2, str(deleted))
        r4, _ = store.search(None, "delta", 10)
        check("store.after_delete", {x["id"] for x in r4} == {"c2"}, str([x["id"] for x in r4]))
    finally:
        import shutil
        shutil.rmtree(root, ignore_errors=True)


def test_http():
    try:
        from fastapi.testclient import TestClient
    except Exception as exc:
        print("[SKIP] http (httpx/fastapi missing: %s)" % exc)
        return
    from sean_worker.config import Settings
    from sean_worker.server import build_app

    root = tempfile.mkdtemp(prefix="sean-http-")
    try:
        settings = Settings(host="127.0.0.1", port=8765,
                            data_dir=os.path.join(root, "data"),
                            lancedb_path=os.path.join(root, "lancedb"),
                            embedding_dim=DIM)
        with TestClient(build_app(settings)) as c:
            check("http.health", c.get("/health").json() == {"status": "ok"})
            r = c.post("/index", json={"chunks": [
                {"id": "h1", "knowledge_id": "k1", "text": "hello world",
                 "embedding": vec(1), "acl_policy_id": "p1", "page": 0, "metadata": {}},
            ]})
            check("http.index", r.json().get("indexed") == 1, r.text)
            r = c.post("/search", json={"vector": vec(1), "text": "hello", "top_k": 2})
            check("http.search", len(r.json().get("results", [])) >= 1, r.text)
    finally:
        import shutil
        shutil.rmtree(root, ignore_errors=True)


if __name__ == "__main__":
    print("SEAN worker smoke test (embedding dim=%d)" % DIM)
    test_parse()
    test_store()
    test_http()
    print("")
    if failures:
        print("FAILED: " + ", ".join(failures))
        sys.exit(1)
    print("All smoke checks passed.")
