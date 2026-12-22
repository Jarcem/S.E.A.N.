"""SEAN worker sidecar: Docling parsing + LanceDB retrieval over HTTP.

Launched by the Go server via ``python -m sean_worker`` (with ``python/``
on ``sys.path``). See ``server.main``.
"""

__version__ = "1.0.0"

from .server import build_app, main  # noqa: F401
