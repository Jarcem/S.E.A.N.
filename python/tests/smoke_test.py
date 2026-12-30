"""Standalone smoke test (no pytest required).

Run from the repo root:

    python python/tests/smoke_test.py

Exercises parse (against a fake docling module), and LanceDB table creation /
write / hybrid search / ACL filtering / delete, plus the storage-governance
contracts: single-commit merge_insert upserts, replace_knowledge_ids, idempotent
FTS/index setup, /maintain + /stats, write-lock timeouts, concurrency and the
offline ``python -m sean_worker.maintain`` CLI. Exits non-zero on any failure.
"""

import contextlib
import io
import json
import os
import shutil
import subprocess
import sys
import tempfile
import threading
import time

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


def make_chunk(cid, kid, text, embedding=None, acl="p1", page=0, metadata=None):
    return {
        "id": cid,
        "knowledge_id": kid,
        "text": text,
        "embedding": vec(1) if embedding is None else embedding,
        "acl_policy_id": acl,
        "page": page,
        "metadata": {} if metadata is None else metadata,
    }


def table_dir(lancedb_path, table="chunks"):
    return os.path.join(lancedb_path, f"{table}.lance")


def version_files(lancedb_path, table="chunks"):
    return sorted(os.listdir(os.path.join(table_dir(lancedb_path, table), "_versions")))


def index_dirs(lancedb_path, table="chunks"):
    path = os.path.join(table_dir(lancedb_path, table), "_indices")
    try:
        return sorted(os.listdir(path))
    except FileNotFoundError:
        return []


def wait_until(condition, timeout=20.0, interval=0.05):
    deadline = time.monotonic() + timeout
    while time.monotonic() < deadline:
        value = condition()
        if value:
            return value
        time.sleep(interval)
    return condition()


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
            make_chunk("c1", "k1", "alpha beta gamma", v1, "p1", 0, {"m": 1}),
            make_chunk("c2", "k2", "delta epsilon zeta", v2, "p2", 1, {"m": 2}),
            make_chunk("c3", "k3", "eta theta iota", v3, "p1", 2, {"m": 3}),
        ]
        result = store.upsert(chunks)
        check("store.upsert", result.indexed == 3, str(result))
        check("store.upsert_dict_access", result["indexed"] == 3 and result["version"] > 0, str(result))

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
        shutil.rmtree(root, ignore_errors=True)


def test_write_semantics():
    from sean_worker.vectorstore import VectorStore, VectorStoreError

    root = tempfile.mkdtemp(prefix="sean-write-")
    try:
        lancedb_path = os.path.join(root, "lancedb")
        store = VectorStore(lancedb_path, "chunks", DIM)
        base = store.stats()
        check("write.initial_fts_ready", base["fts_ready"] is True, str(base))
        check(
            "write.initial_scalar_indices",
            {"id_idx", "knowledge_id_idx", "acl_policy_id_idx"} <= set(base["indices"]),
            str(base["indices"]),
        )
        v0 = base["version"]
        batch = [
            make_chunk("w1", "wk1", "alpha shared one", vec(1)),
            make_chunk("w2", "wk1", "bravo shared two", vec(0, 1)),
            make_chunk("w3", "wk2", "charlie shared three", vec(0, 0, 1)),
        ]
        r1 = store.upsert(batch)
        s1 = store.stats()
        check("write.first_indexed", r1.indexed == 3, str(r1))
        check(
            "write.first_result_fields",
            r1.replaced_knowledge_ids == [] and r1.removed_chunks == 0 and r1["removed_chunks"] == 0,
            str(r1),
        )
        check("write.first_version_delta_le1", 1 <= r1.version - v0 <= 1, f"delta={r1.version - v0}")
        check("write.first_rows", s1["rows"] == 3, str(s1["rows"]))
        check("write.first_fts_ready_still", s1["fts_ready"] is True, str(s1))

        # Re-indexing the same ids updates in place: rows do not grow and one request
        # commits at most one new version.
        v1 = s1["version"]
        batch2 = [
            make_chunk("w1", "wk1", "alpha shared one updated", vec(1)),
            make_chunk("w2", "wk1", "bravo shared two updated", vec(0, 1)),
            make_chunk("w3", "wk2", "charlie shared three updated", vec(0, 0, 1)),
        ]
        r2 = store.upsert(batch2)
        s2 = store.stats()
        check("write.repeat_rows_unchanged", s2["rows"] == 3, str(s2["rows"]))
        check("write.repeat_version_delta_le1", r2.version - v1 <= 1, f"delta={r2.version - v1}")
        check("write.repeat_removed_zero", r2.removed_chunks == 0, str(r2))
        r_after, _ = store.search(None, "updated", 10)
        check("write.repeat_updated_text_searchable", len(r_after) == 3, str(len(r_after)))

        # Empty upsert without replace is a pure no-op.
        v_before_noop = store.stats()["version"]
        r_noop = store.upsert([])
        check("write.empty_noop", r_noop.indexed == 0 and store.stats()["version"] == v_before_noop)

        # Invalid input is rejected before any write (version and rows unchanged).
        v_before_invalid = store.stats()["version"]
        invalid_cases = [
            ("dim", [make_chunk("bad-dim", "wk1", "x", [1.0, 2.0])]),
            ("missing_id", [{"knowledge_id": "wk1", "text": "x", "embedding": vec(1)}]),
            ("missing_kid", [{"id": "bad-kid", "text": "x", "embedding": vec(1)}]),
            ("duplicate_ids", [make_chunk("dup", "wk1", "a"), make_chunk("dup", "wk1", "b")]),
            ("bad_page", [make_chunk("bad-page", "wk1", "x", page="not-a-number")]),
            ("nan", [make_chunk("bad-nan", "wk1", "x", [float("nan")] * DIM)]),
        ]
        for name, chunks in invalid_cases:
            raised = False
            try:
                store.upsert(chunks)
            except VectorStoreError:
                raised = True
            except Exception:
                raised = False
            check(f"write.invalid_{name}", raised)
        s_invalid = store.stats()
        check(
            "write.invalid_no_write",
            s_invalid["version"] == v_before_invalid and s_invalid["rows"] == 3,
            f"version={s_invalid['version']} rows={s_invalid['rows']}",
        )
    finally:
        shutil.rmtree(root, ignore_errors=True)


def test_replace():
    from sean_worker.vectorstore import VectorStore

    root = tempfile.mkdtemp(prefix="sean-replace-")
    try:
        store = VectorStore(os.path.join(root, "lancedb"), "chunks", DIM)
        store.upsert([
            make_chunk("c1", "k1", "alpha one", vec(1)),
            make_chunk("c2", "k1", "alpha two", vec(0, 1)),
            make_chunk("c3", "k2", "bravo one", vec(0, 0, 1)),
            make_chunk("c4", "k2", "bravo two", vec(0, 0, 0, 1)),
            make_chunk("c5", "k3", "charlie one", vec(1, 1)),
        ])
        v0 = store.stats()["version"]

        # Replace k1's entire chunk set: c1 is updated, c2 is old and removed,
        # c1b is new; k2 and k3 rows must be untouched.
        r = store.upsert(
            [
                make_chunk("c1", "k1", "alpha one replaced", vec(1)),
                make_chunk("c1b", "k1", "alpha new chunk", vec(1, 2)),
            ],
            replace_knowledge_ids=["k1"],
        )
        s = store.stats()
        check("replace.indexed", r.indexed == 2, str(r))
        check("replace.echo_ids", r.replaced_knowledge_ids == ["k1"], str(r))
        check("replace.removed_chunks", r.removed_chunks == 1, str(r))
        check("replace.version_delta_le1", r.version - v0 <= 1, f"delta={r.version - v0}")
        check("replace.rows", s["rows"] == 5, str(s["rows"]))
        remaining, _ = store.search(None, "alpha", 20)
        ids = {x["id"] for x in remaining}
        check("replace.old_chunk_gone", "c2" not in ids, str(ids))
        check("replace.new_chunk_present", {"c1", "c1b"} <= ids, str(ids))
        for word, want in (("bravo", {"c3", "c4"}), ("charlie", {"c5"})):
            hits, _ = store.search(None, word, 20)
            check(f"replace.other_knowledge_{word}", {x["id"] for x in hits} == want, str([x["id"] for x in hits]))

        # Repeating the same replace is idempotent (no rows or versions removed).
        v_before_repeat = store.stats()["version"]
        r_repeat = store.upsert(
            [
                make_chunk("c1", "k1", "alpha one replaced", vec(1)),
                make_chunk("c1b", "k1", "alpha new chunk", vec(1, 2)),
            ],
            replace_knowledge_ids=["k1"],
        )
        check(
            "replace.repeat_no_rows_added",
            store.stats()["rows"] == 5 and r_repeat.removed_chunks == 0 and r_repeat.version - v_before_repeat <= 1,
            str(r_repeat),
        )

        # Replacing with an empty chunk set clears that knowledge only.
        r_empty = store.upsert([], replace_knowledge_ids=["k2"])
        check("replace.empty_chunks_indexed", r_empty.indexed == 0, str(r_empty))
        check("replace.empty_chunks_removed", r_empty.removed_chunks == 2, str(r_empty))
        check("replace.empty_chunks_rows", store.stats()["rows"] == 3, str(store.stats()["rows"]))
        hits, _ = store.search(None, "charlie", 10)
        check("replace.empty_chunks_other_kept", {x["id"] for x in hits} == {"c5"}, str([x["id"] for x in hits]))

        # Knowledge ids containing quotes must be escaped in the delete predicate
        # and must never remove another knowledge's rows.
        store.upsert([
            make_chunk("q1", "k'quote", "quoted token one", vec(1)),
            make_chunk("q2", "k-other", "other token two", vec(0, 1)),
        ])
        r_quote = store.upsert([], replace_knowledge_ids=["k'quote"])
        check("replace.quoted_id_removed", r_quote.removed_chunks == 1, str(r_quote))
        hits, _ = store.search(None, "other token", 10)
        check("replace.quoted_id_other_kept", {x["id"] for x in hits} == {"q2"}, str([x["id"] for x in hits]))
    finally:
        shutil.rmtree(root, ignore_errors=True)


def test_fts_and_meta_idempotency():
    from sean_worker.vectorstore import META_FILENAME, VectorStore, VectorStoreError

    root = tempfile.mkdtemp(prefix="sean-fts-")
    try:
        lancedb_path = os.path.join(root, "lancedb")
        store = VectorStore(lancedb_path, "chunks", DIM)
        store.upsert([
            make_chunk("f1", "fk1", "zebra fulcrum alpha", vec(1)),
            make_chunk("f2", "fk2", "zebra fulcrum bravo", vec(0, 1)),
        ])
        v1 = store.stats()["version"]
        files1 = version_files(lancedb_path)
        meta_path = os.path.join(lancedb_path, META_FILENAME)
        check("fts.meta_file_exists", os.path.isfile(meta_path), meta_path)
        meta = json.load(open(meta_path, encoding="utf-8"))
        check(
            "fts.meta_fields",
            meta.get("schema_version") == 1 and meta.get("fts_config_version") == 1 and meta.get("embedding_dim") == DIM,
            str(meta),
        )

        # Second open with matching metadata: no LanceDB write, no version bump,
        # no new version files, FTS still ready and searchable.
        store2 = VectorStore(lancedb_path, "chunks", DIM)
        check("fts.second_open_version", store2.stats()["version"] == v1, f"{store2.stats()['version']} != {v1}")
        check("fts.second_open_files", version_files(lancedb_path) == files1, str(version_files(lancedb_path)))
        check("fts.second_open_ready", store2.stats()["fts_ready"] is True)
        hits, _ = store2.search(None, "zebra", 10)
        check("fts.second_open_search", {x["id"] for x in hits} == {"f1", "f2"}, str([x["id"] for x in hits]))

        # FTS config version change triggers an explicit rebuild and advances meta.
        meta["fts_config_version"] = 0
        with open(meta_path, "w", encoding="utf-8") as fh:
            json.dump(meta, fh)
        store3 = VectorStore(lancedb_path, "chunks", DIM)
        s3 = store3.stats()
        reloaded = json.load(open(meta_path, encoding="utf-8"))
        check("fts.config_change_rebuilds", s3["version"] > v1 and s3["fts_ready"] is True, f"v={s3['version']} was {v1}")
        check("fts.config_change_meta_updated", reloaded.get("fts_config_version") == 1, str(reloaded))
        hits, _ = store3.search(vec(1), "zebra", 10)
        check("fts.config_change_search", {x["id"] for x in hits} == {"f1", "f2"}, str([x["id"] for x in hits]))

        # Schema-version change also rebuilds indexes explicitly.
        st = store3.stats()
        reloaded["schema_version"] = 0
        with open(meta_path, "w", encoding="utf-8") as fh:
            json.dump(reloaded, fh)
        store4 = VectorStore(lancedb_path, "chunks", DIM)
        s4 = store4.stats()
        check("fts.schema_change_rebuilds", s4["version"] > st["version"] and s4["fts_ready"] is True, f"v={s4['version']} was {st['version']}")

        # A missing FTS index is recreated on startup without rewriting healthy
        # scalar indexes.
        store4._table.drop_index("text_idx")
        v_missing = store4.stats()["version"]
        store5 = VectorStore(lancedb_path, "chunks", DIM)
        s5 = store5.stats()
        check("fts.missing_index_recreated", s5["fts_ready"] is True and s5["version"] > v_missing, f"v={s5['version']} was {v_missing}")
        hits, _ = store5.search(None, "fulcrum", 10)
        check("fts.recreated_search", {x["id"] for x in hits} == {"f1", "f2"}, str([x["id"] for x in hits]))

        # A dimension change must not silently reuse the old table.
        raised = False
        try:
            VectorStore(lancedb_path, "chunks", DIM + 1)
        except VectorStoreError as exc:
            raised = "embedding dimension changed" in str(exc)
        check("fts.dim_mismatch_rejected", raised)
    finally:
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
        settings = Settings(
            host="127.0.0.1", port=8765,
            data_dir=os.path.join(root, "data"),
            lancedb_path=os.path.join(root, "lancedb"),
            embedding_dim=DIM,
        )
        with TestClient(build_app(settings)) as c:
            check("http.health", c.get("/health").json() == {"status": "ok"})
            r = c.post("/index", json={"chunks": [
                make_chunk("h1", "hk1", "hello world", vec(1)),
                make_chunk("h2", "hk1", "hello old chunk", vec(0, 1)),
            ]})
            body = r.json()
            check("http.index", body.get("indexed") == 2, r.text)
            check(
                "http.index_extended_fields",
                body.get("version", 0) > 0 and body.get("replaced_knowledge_ids") == [] and body.get("removed_chunks") == 0,
                r.text,
            )
            r = c.post("/search", json={"vector": vec(1), "text": "hello", "top_k": 2})
            check("http.search", len(r.json().get("results", [])) >= 1, r.text)

            # Replace through /index: old chunk h2 for hk1 goes away, hk2 rows stay.
            c.post("/index", json={"chunks": [make_chunk("h3", "hk2", "other knowledge", vec(0, 0, 1))]})
            r = c.post("/index", json={
                "chunks": [make_chunk("h1", "hk1", "hello world replaced", vec(1))],
                "replace_knowledge_ids": ["hk1"],
            })
            body = r.json()
            check(
                "http.index_replace",
                body.get("indexed") == 1 and body.get("replaced_knowledge_ids") == ["hk1"] and body.get("removed_chunks") == 1,
                r.text,
            )
            hits = c.post("/search", json={"text": "other knowledge", "top_k": 10}).json()["results"]
            check("http.index_replace_keeps_other", {x["id"] for x in hits} == {"h3"}, str([x["id"] for x in hits]))

            # Empty delete is a no-op and does not bump the table version.
            before = c.get("/stats").json()
            r = c.post("/delete", json={"knowledge_ids": []})
            after = c.get("/stats").json()
            check("http.delete_empty", r.json().get("deleted") == 0, r.text)
            check("http.delete_empty_no_version", after["version"] == before["version"], f"{after['version']} != {before['version']}")

            # Invalid embedding dimensions return 400, not 500, and do not write.
            bad = c.post("/index", json={"chunks": [make_chunk("bad", "hk1", "bad", [1.0, 2.0])]})
            check("http.index_bad_dim_400", bad.status_code == 400, f"{bad.status_code} {bad.text}")
            check("http.index_bad_dim_no_version", c.get("/stats").json()["version"] == after["version"])

            # /stats contract.
            st = c.get("/stats")
            check("http.stats_status", st.status_code == 200, st.text)
            st_json = st.json()
            required = {
                "version", "rows", "deleted_rows", "fragments", "small_fragments",
                "total_bytes", "indices", "last_maintenance", "fts_ready", "embedding_dim",
            }
            check("http.stats_fields", required <= set(st_json), str(sorted(st_json)))
            check(
                "http.stats_values",
                st_json["fts_ready"] is True
                and st_json["embedding_dim"] == DIM
                and st_json["rows"] == 2
                and st_json["total_bytes"] > 0
                and {"id_idx", "knowledge_id_idx", "acl_policy_id_idx", "text_idx"} <= set(st_json["indices"]),
                str(st_json),
            )
            check(
                "http.stats_last_maintenance_shape",
                set(st_json["last_maintenance"]) == {"at", "ok", "error"},
                str(st_json["last_maintenance"]),
            )
            check(
                "http.stats_no_error",
                st_json.get("error") == "",
                str(st_json.get("error")),
            )
    finally:
        shutil.rmtree(root, ignore_errors=True)


def test_maintenance_http():
    try:
        from fastapi.testclient import TestClient
    except Exception as exc:
        print("[SKIP] maintenance http (httpx/fastapi missing: %s)" % exc)
        return
    from sean_worker.config import Settings
    from sean_worker.server import build_app

    root = tempfile.mkdtemp(prefix="sean-maint-")
    try:
        lancedb_path = os.path.join(root, "data", "lancedb")
        settings = Settings(
            host="127.0.0.1", port=8765,
            data_dir=os.path.join(root, "data"),
            lancedb_path=lancedb_path,
            embedding_dim=DIM,
        )
        with TestClient(build_app(settings)) as c:
            # Several separate commits create multiple fragments and versions.
            for batch in range(6):
                chunks = [
                    make_chunk(f"m{batch}_{i}", f"mk{batch}", f"maintenance batchword {batch} item{i}", vec(1, batch, i))
                    for i in range(2)
                ]
                r = c.post("/index", json={"chunks": chunks})
                check(f"maint.seed_batch_{batch}", r.status_code == 200, r.text[:120])
            r = c.post("/delete", json={"knowledge_ids": ["mk0", "mk1"]})
            check("maint.seed_delete", r.status_code == 200 and r.json().get("deleted") == 4, r.text)

            before = c.get("/stats").json()
            vfiles_before = len(version_files(lancedb_path))
            idirs_before = len(index_dirs(lancedb_path))
            check("maint.before_fragmented", before["fragments"] >= 2, str(before["fragments"]))
            check("maint.before_rows", before["rows"] == 8, str(before["rows"]))

            r = c.post("/maintain", json={"cleanup_older_than_seconds": 0, "delete_unverified": True, "compact": True})
            check("maint.accepted", r.status_code == 202, f"{r.status_code} {r.text}")
            job_id = r.json().get("job_id", "")
            check("maint.job_id", bool(job_id), r.text)

            def completed():
                st = c.get("/stats").json()
                lm = st.get("last_maintenance") or {}
                return st if lm.get("at") and lm.get("ok") is True else None

            after = wait_until(completed, timeout=25.0)
            check("maint.completed", bool(after), str(c.get("/stats").json().get("last_maintenance")))
            if after:
                check("maint.last_ok", after["last_maintenance"]["ok"] is True, str(after["last_maintenance"]))
                check("maint.rows_preserved", after["rows"] == 8, str(after["rows"]))
                check("maint.fragments_compacted", after["fragments"] <= before["fragments"], f"{after['fragments']} > {before['fragments']}")
                check("maint.deleted_rows_cleared", after["deleted_rows"] == 0, str(after["deleted_rows"]))
                check("maint.fts_ready", after["fts_ready"] is True)
                vfiles_after = len(version_files(lancedb_path))
                idirs_after = len(index_dirs(lancedb_path))
                check("maint.version_files_reduced", vfiles_after < vfiles_before, f"{vfiles_after} !< {vfiles_before}")
                check("maint.index_dirs_not_grown", idirs_after <= idirs_before, f"{idirs_after} > {idirs_before}")
                # Search still works after compaction/cleanup.
                hits = c.post("/search", json={"vector": vec(1), "text": "maintenance batchword", "top_k": 20}).json()
                ids = {x["id"] for x in hits.get("results", [])}
                expected = {f"m{b}_{i}" for b in range(2, 6) for i in range(2)}
                check("maint.search_after", expected <= ids, f"missing={sorted(expected - ids)}")

            # A second /maintain while the first is still running (blocked on the
            # write lock) returns the same job id (single flight). The background
            # job also fails cleanly when it cannot obtain the lock in time.
            app_store = c.app.state.vector_store
            check("maint.app_state_store", app_store is not None)
            prev_at = c.get("/stats").json()["last_maintenance"]["at"]
            app_store._write_lock.acquire()
            try:
                r1 = c.post("/maintain", json={"cleanup_older_than_seconds": 3600, "compact": True})
                r2 = c.post("/maintain", json={"cleanup_older_than_seconds": 3600, "compact": True})
                check("maint.single_flight_status", r1.status_code == 202 and r2.status_code == 202, f"{r1.status_code} {r2.status_code}")
                check(
                    "maint.single_flight_same_job",
                    r1.json().get("job_id") == r2.json().get("job_id") and bool(r1.json().get("job_id")),
                    f"{r1.json()} {r2.json()}",
                )
                # Lock timeout default is 30s; app uses the default here, so release
                # shortly and let the job succeed instead of waiting 30s.
                time.sleep(0.1)
            finally:
                app_store._write_lock.release()

            def second_completed():
                st = c.get("/stats").json()
                lm = st.get("last_maintenance") or {}
                return st if lm.get("at") and lm.get("at") != prev_at and lm.get("ok") is True else None

            second = wait_until(second_completed, timeout=25.0)
            check("maint.single_flight_job_completes", bool(second), str(c.get("/stats").json().get("last_maintenance")))

            # Validation: negative cleanup window is rejected.
            bad = c.post("/maintain", json={"cleanup_older_than_seconds": -5})
            check("maint.negative_rejected", bad.status_code == 422, f"{bad.status_code} {bad.text}")
    finally:
        shutil.rmtree(root, ignore_errors=True)


def test_lock_timeout_and_busy():
    try:
        from fastapi.testclient import TestClient
    except Exception as exc:
        print("[SKIP] lock timeout (httpx/fastapi missing: %s)" % exc)
        return
    from sean_worker.config import Settings
    from sean_worker.server import build_app
    from sean_worker.vectorstore import VectorStore, VectorStoreBusy

    root = tempfile.mkdtemp(prefix="sean-lock-")
    try:
        lancedb_path = os.path.join(root, "lancedb")
        store = VectorStore(lancedb_path, "chunks", DIM, lock_timeout=0.15)
        store.upsert([make_chunk("l1", "lk1", "lock token", vec(1))])
        v_before = store.stats()["version"]
        store._write_lock.acquire()
        busy = False
        try:
            store.upsert([make_chunk("l2", "lk2", "blocked token", vec(0, 1))])
        except VectorStoreBusy as exc:
            busy = "timeout" in str(exc).lower()
        except Exception:
            busy = False
        finally:
            store._write_lock.release()
        check("lock.upsert_busy", busy)
        check("lock.no_version_bump_when_busy", store.stats()["version"] == v_before)

        settings = Settings(
            host="127.0.0.1", port=8765,
            data_dir=os.path.join(root, "data"),
            lancedb_path=lancedb_path,
            embedding_dim=DIM,
            lock_timeout_seconds=0.2,
        )
        app = build_app(settings)
        with TestClient(app) as c:
            app_store = app.state.vector_store
            app_store._write_lock.acquire()
            try:
                r = c.post("/index", json={"chunks": [make_chunk("l3", "lk3", "blocked http", vec(0, 0, 1))]})
                check("lock.http_index_503", r.status_code == 503, f"{r.status_code} {r.text}")
                r = c.post("/delete", json={"knowledge_ids": ["lk1"]})
                check("lock.http_delete_503", r.status_code == 503, f"{r.status_code} {r.text}")
                r = c.get("/stats")
                check("lock.http_stats_ok_without_lock", r.status_code == 200, r.text)
                r = c.post("/search", json={"vector": vec(1), "text": "lock token", "top_k": 5})
                check("lock.http_search_ok_without_lock", r.status_code == 200 and r.json().get("total", 0) >= 1, r.text)

                # Background maintenance cannot get the lock in time -> recorded as
                # a failed last_maintenance with a clear error (not a silent hang).
                r = c.post("/maintain", json={"cleanup_older_than_seconds": 3600, "compact": True})
                check("lock.maintain_accepted", r.status_code == 202, r.text)

                def failed():
                    st = c.get("/stats").json()
                    lm = st.get("last_maintenance") or {}
                    return st if lm.get("at") and lm.get("ok") is False else None

                st = wait_until(failed, timeout=10.0)
                check("lock.maintain_failure_recorded", bool(st), str(c.get("/stats").json().get("last_maintenance")))
                if st:
                    check(
                        "lock.maintain_error_message",
                        "write lock timeout" in (st["last_maintenance"].get("error") or "").lower(),
                        str(st["last_maintenance"]),
                    )
            finally:
                app_store._write_lock.release()
            check("lock.released_version_unchanged", c.get("/stats").json()["version"] == v_before)
    finally:
        shutil.rmtree(root, ignore_errors=True)


def test_concurrency():
    from sean_worker.vectorstore import VectorStore

    root = tempfile.mkdtemp(prefix="sean-concurrent-")
    try:
        store = VectorStore(os.path.join(root, "lancedb"), "chunks", DIM)
        errors = []
        threads_n = 3
        batches = 5
        per_batch = 2
        total = threads_n * batches * per_batch

        def writer(tid):
            for b in range(batches):
                try:
                    store.upsert([
                        make_chunk(f"t{tid}-{b}-{i}", f"tk{tid}-{b}", f"concurrent batchword t{tid} b{b} i{i}", vec(1, tid, b, i))
                        for i in range(per_batch)
                    ])
                except Exception as exc:  # noqa: BLE001 - collected for assertion
                    errors.append(f"writer {tid} b{b}: {type(exc).__name__}: {exc}")

        def maintainer():
            for _ in range(2):
                try:
                    store.maintain(cleanup_older_than_seconds=3600, delete_unverified=False, compact=True)
                except Exception as exc:  # noqa: BLE001
                    errors.append(f"maintainer: {type(exc).__name__}: {exc}")
                time.sleep(0.01)

        threads = [threading.Thread(target=writer, args=(tid,)) for tid in range(threads_n)]
        threads.append(threading.Thread(target=maintainer))
        for t in threads:
            t.start()
        for t in threads:
            t.join(timeout=90)
        alive = [t.name for t in threads if t.is_alive()]
        check("concurrent.no_errors", not errors, "; ".join(errors[:3]))
        check("concurrent.threads_finished", not alive, str(alive))
        stats = store.stats()
        check("concurrent.rows_no_loss", stats["rows"] == total, f"{stats['rows']} != {total}")
        hits, _ = store.search(vec(1), "concurrent batchword", 1000)
        ids = {x["id"] for x in hits}
        expected = {f"t{tid}-{b}-{i}" for tid in range(threads_n) for b in range(batches) for i in range(per_batch)}
        check("concurrent.all_searchable", ids == expected, f"missing={len(expected - ids)} extra={len(ids - expected)}")
        check("concurrent.fts_ready", stats["fts_ready"] is True)
    finally:
        shutil.rmtree(root, ignore_errors=True)


def test_offline_cli():
    from sean_worker.maintain import main as maintain_main
    from sean_worker.vectorstore import VectorStore

    root = tempfile.mkdtemp(prefix="sean-cli-")
    try:
        data_dir = os.path.join(root, "data")
        lancedb_path = os.path.join(data_dir, "lancedb")
        store = VectorStore(lancedb_path, "chunks", DIM)
        for b in range(4):
            store.upsert([
                make_chunk(f"o{b}_{i}", f"ok{b}", f"offline cliword batch {b} item{i}", vec(1, b, i))
                for i in range(2)
            ])
        store.delete_by_knowledge_ids(["ok0", "ok1"])
        vfiles_before = len(version_files(lancedb_path))
        fragments_before = store.stats()["fragments"]
        check("cli.fixture_fragmented", fragments_before >= 2 and store.stats()["rows"] == 4, str(store.stats()))

        out = io.StringIO()
        err = io.StringIO()
        with contextlib.redirect_stdout(out), contextlib.redirect_stderr(err):
            rc = maintain_main([
                "--data-dir", data_dir,
                "--older-than-seconds", "0",
                "--delete-unverified",
                "--compact",
            ])
        check("cli.maintenance_exit", rc == 0, f"rc={rc} stderr={err.getvalue()[:200]}")
        payload = json.loads(out.getvalue()) if out.getvalue().strip() else {}
        check("cli.maintenance_json", payload.get("ok") is True, str(payload)[:200])
        maint = payload.get("maintenance") or {}
        stats = payload.get("stats") or {}
        check("cli.maintenance_result", maint.get("ok") is True and maint.get("compacted") is True, str(maint)[:200])
        check(
            "cli.maintenance_cleanup_window",
            maint.get("cleanup_older_than_seconds") == 0 and maint.get("delete_unverified") is True,
            str(maint)[:200],
        )
        check("cli.rows_preserved", stats.get("rows") == 4, str(stats.get("rows")))
        check(
            "cli.fragments_reduced",
            stats.get("fragments", 99) <= fragments_before,
            f"{stats.get('fragments')} > {fragments_before}",
        )
        check("cli.version_files_reduced", len(version_files(lancedb_path)) < vfiles_before, f"{len(version_files(lancedb_path))} !< {vfiles_before}")
        check("cli.last_maintenance_recorded", (stats.get("last_maintenance") or {}).get("ok") is True, str(stats.get("last_maintenance")))

        # --stats is read-only: no version bump. Use a fresh handle because the
        # CLI above opened its own VectorStore and advanced the table version.
        fresh = VectorStore(lancedb_path, "chunks", DIM)
        version_before = fresh.stats()["version"]
        out2 = io.StringIO()
        err2 = io.StringIO()
        with contextlib.redirect_stdout(out2), contextlib.redirect_stderr(err2):
            rc2 = maintain_main(["--stats", "--data-dir", data_dir])
        check("cli.stats_exit", rc2 == 0, f"rc={rc2} stderr={err2.getvalue()[:200]}")
        payload2 = json.loads(out2.getvalue()) if out2.getvalue().strip() else {}
        check("cli.stats_fields", isinstance(payload2.get("stats"), dict) and payload2["stats"].get("fts_ready") is True, str(payload2)[:200])
        reopened = VectorStore(lancedb_path, "chunks", DIM)
        check("cli.stats_read_only", reopened.stats()["version"] == version_before, f"{reopened.stats()['version']} != {version_before}")
        hits, _ = reopened.search(vec(1), "offline cliword", 20)
        check("cli.search_after", {x["id"] for x in hits} == {"o2_0", "o2_1", "o3_0", "o3_1"}, str([x["id"] for x in hits]))

        # Run through ``python -m sean_worker.maintain`` as a real subprocess.
        cp = subprocess.run(
            [sys.executable, "-m", "sean_worker.maintain", "--stats", "--data-dir", data_dir],
            cwd=PYTHON_DIR, capture_output=True, text=True, timeout=60,
        )
        sub_payload = json.loads(cp.stdout) if cp.returncode == 0 and cp.stdout.strip() else {}
        check("cli.subprocess_stats", cp.returncode == 0 and sub_payload.get("ok") is True, f"rc={cp.returncode} stderr={cp.stderr[:200]}")

        # Missing path -> clear error, non-zero exit.
        out3 = io.StringIO()
        err3 = io.StringIO()
        with contextlib.redirect_stdout(out3), contextlib.redirect_stderr(err3):
            rc3 = maintain_main(["--stats", "--data-dir", os.path.join(root, "does-not-exist")])
        check("cli.missing_path_exit", rc3 == 2, f"rc={rc3}")
        check("cli.missing_path_message", "not found" in err3.getvalue().lower(), err3.getvalue()[:200])

        # Missing dependency -> clear message instead of a raw traceback.
        fake_deps = os.path.join(root, "fake_deps")
        os.makedirs(fake_deps, exist_ok=True)
        with open(os.path.join(fake_deps, "lancedb.py"), "w", encoding="utf-8") as fh:
            fh.write("raise ImportError('simulated missing lancedb')\n")
        env = dict(os.environ)
        env["PYTHONPATH"] = fake_deps + os.pathsep + PYTHON_DIR
        cp2 = subprocess.run(
            [sys.executable, "-m", "sean_worker.maintain", "--stats", "--data-dir", data_dir],
            cwd=PYTHON_DIR, capture_output=True, text=True, timeout=60, env=env,
        )
        check("cli.missing_dependency_exit", cp2.returncode == 2, f"rc={cp2.returncode} stderr={cp2.stderr[:200]}")
        check(
            "cli.missing_dependency_message",
            "missing dependency" in cp2.stderr.lower() and "lancedb" in cp2.stderr.lower(),
            cp2.stderr[:300],
        )
    finally:
        shutil.rmtree(root, ignore_errors=True)


if __name__ == "__main__":
    print("SEAN worker smoke test (embedding dim=%d)" % DIM)
    test_parse()
    test_store()
    test_write_semantics()
    test_replace()
    test_fts_and_meta_idempotency()
    test_http()
    test_maintenance_http()
    test_lock_timeout_and_busy()
    test_concurrency()
    test_offline_cli()
    print("")
    if failures:
        print("FAILED: " + ", ".join(failures))
        sys.exit(1)
    print("All smoke checks passed.")
