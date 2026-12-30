"""Offline LanceDB maintenance CLI.

Run from the repository root (with the worker virtualenv active)::

    python -m sean_worker.maintain \
        --data-dir data --older-than-seconds 0 --delete-unverified --compact

The command shares :meth:`sean_worker.vectorstore.VectorStore.maintain` with
``POST /maintain``; it exists for stop-write maintenance windows (for example
the first full version cleanup, which can remove every old LanceDB version
with ``--older-than-seconds 0``). ``--stats`` only reads table metadata and
prints JSON; it never writes. Errors and missing optional dependencies exit
non-zero with a single clear message on stderr.
"""

import argparse
import json
import os
import sys
from typing import List, Optional

DEFAULT_TABLE = "chunks"
DEFAULT_LOCK_TIMEOUT = 30.0


def _non_negative_int(value: str) -> int:
    try:
        parsed = int(value)
    except (TypeError, ValueError):
        raise argparse.ArgumentTypeError("must be an integer number of seconds")
    if parsed < 0:
        raise argparse.ArgumentTypeError("must be >= 0")
    return parsed


def _positive_float(value: str) -> float:
    try:
        parsed = float(value)
    except (TypeError, ValueError):
        raise argparse.ArgumentTypeError("must be a number")
    if parsed <= 0:
        raise argparse.ArgumentTypeError("must be > 0")
    return parsed


def build_parser() -> argparse.ArgumentParser:
    parser = argparse.ArgumentParser(
        prog="python -m sean_worker.maintain",
        description=(
            "Compact and clean the SEAN LanceDB index. Use during a stop-write "
            "maintenance window; run the worker's /maintain endpoint for online "
            "maintenance."
        ),
    )
    parser.add_argument(
        "--data-dir",
        default=os.environ.get("SEAN_DATA_DIR") or "data",
        help="SEAN data directory (default: SEAN_DATA_DIR or ./data)",
    )
    parser.add_argument(
        "--lancedb-path",
        default=os.environ.get("LANCEDB_PATH") or "",
        help="LanceDB directory (default: LANCEDB_PATH or <data-dir>/lancedb)",
    )
    parser.add_argument(
        "--table",
        default=DEFAULT_TABLE,
        help=f"LanceDB table name (default: {DEFAULT_TABLE})",
    )
    parser.add_argument(
        "--embedding-dim",
        type=int,
        default=None,
        help="Vector dimension; auto-detected from the existing table when omitted",
    )
    parser.add_argument(
        "--older-than-seconds",
        type=_non_negative_int,
        default=None,
        help=(
            "Remove LanceDB versions older than this many seconds (0 = keep only "
            "the latest version; default: SEAN_VECTOR_CLEANUP_OLDER_THAN or 3600)"
        ),
    )
    parser.add_argument(
        "--delete-unverified",
        action="store_true",
        help="Delete unverified files not referenced by the latest table version",
    )
    parser.add_argument(
        "--compact",
        action="store_true",
        help="Compact small fragments and refresh indexes (the default action)",
    )
    parser.add_argument(
        "--stats",
        action="store_true",
        help="Print table/index statistics as JSON and exit (read-only)",
    )
    parser.add_argument(
        "--lock-timeout-seconds",
        type=_positive_float,
        default=DEFAULT_LOCK_TIMEOUT,
        help=f"Write lock wait timeout in seconds (default: {DEFAULT_LOCK_TIMEOUT:g})",
    )
    return parser


def _fail(message: str, code: int = 2) -> int:
    print(f"sean_worker.maintain: {message}", file=sys.stderr)
    return code


def main(argv: Optional[List[str]] = None) -> int:
    parser = build_parser()
    args = parser.parse_args(argv)

    try:
        from .vectorstore import (
            VectorStore,
            VectorStoreBusy,
            VectorStoreError,
            default_cleanup_older_than_seconds,
            detect_embedding_dim,
        )
    except Exception as exc:  # missing pyarrow/lancedb and friends
        return _fail(f"missing dependency: {type(exc).__name__}: {exc}", 2)

    data_dir = args.data_dir
    lancedb_path = args.lancedb_path or os.environ.get("LANCEDB_PATH") or os.path.join(
        data_dir, "lancedb"
    )
    table = args.table

    if not lancedb_path or not os.path.isdir(lancedb_path):
        return _fail(
            f"LanceDB directory not found: {lancedb_path!r} (pass --lancedb-path/--data-dir)"
        )
    try:
        existing_dim = detect_embedding_dim(lancedb_path, table)
    except VectorStoreError as exc:
        message = str(exc)
        if "not installed" in message:
            return _fail(f"missing dependency: {message}", 2)
        return _fail(message, 2)
    if existing_dim is None:
        return _fail(f"no LanceDB table {table!r} at {lancedb_path!r}")

    dim = args.embedding_dim if args.embedding_dim is not None else existing_dim
    if dim <= 0:
        return _fail(f"invalid embedding dimension: {dim}")

    maintenance_requested = bool(
        args.compact or args.delete_unverified or args.older_than_seconds is not None
    )
    do_maintenance = maintenance_requested or not args.stats

    cleanup_seconds: Optional[int] = None
    if do_maintenance:
        if args.older_than_seconds is not None:
            cleanup_seconds = int(args.older_than_seconds)
        else:
            cleanup_seconds = default_cleanup_older_than_seconds()

    try:
        store = VectorStore(
            lancedb_path,
            table,
            dim,
            lock_timeout=args.lock_timeout_seconds,
            ensure_indexes=do_maintenance,
        )
    except VectorStoreError as exc:
        message = str(exc)
        if "not installed" in message:
            return _fail(f"missing dependency: {message}", 2)
        return _fail(message, 2)
    except Exception as exc:
        return _fail(f"{type(exc).__name__}: {exc}", 2)

    if not do_maintenance:
        try:
            stats = store.stats()
        except Exception as exc:
            return _fail(f"stats failed: {type(exc).__name__}: {exc}", 1)
        output = {
            "ok": True,
            "data_dir": data_dir,
            "lancedb_path": lancedb_path,
            "table": table,
            "stats": stats,
        }
        print(json.dumps(output, ensure_ascii=False, indent=2, sort_keys=True))
        return 0

    try:
        stats_before = store.stats()
        result = store.maintain(
            cleanup_older_than_seconds=cleanup_seconds,
            delete_unverified=bool(args.delete_unverified),
            compact=True,
        )
    except VectorStoreBusy as exc:
        return _fail(f"write lock busy: {exc}", 1)
    except VectorStoreError as exc:
        return _fail(str(exc), 1)
    except Exception as exc:
        return _fail(f"{type(exc).__name__}: {exc}", 1)

    maintenance = {k: v for k, v in result.items() if k != "stats"}
    output = {
        "ok": bool(result.get("ok", False)),
        "data_dir": data_dir,
        "lancedb_path": lancedb_path,
        "table": table,
        "maintenance": maintenance,
        "stats_before": stats_before,
        "stats": result.get("stats", store.stats()),
    }
    print(json.dumps(output, ensure_ascii=False, indent=2, sort_keys=True))
    return 0 if output["ok"] else 1


if __name__ == "__main__":
    sys.exit(main())
