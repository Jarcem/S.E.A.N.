"""SEAN worker sidecar: Docling parsing + LanceDB retrieval over HTTP.

Launched by the Go server via ``python -m sean_worker`` (with ``python/``
on ``sys.path``). See ``server.main``.
"""

__version__ = "1.5.0"


def __getattr__(name):
    # Import the FastAPI app lazily so ``python -m sean_worker.maintain`` can
    # run (and report missing optional dependencies cleanly) without importing
    # the HTTP server or its optional packages.
    if name in ("build_app", "main"):
        from . import server

        return getattr(server, name)
    raise AttributeError(f"module {__name__!r} has no attribute {name!r}")
