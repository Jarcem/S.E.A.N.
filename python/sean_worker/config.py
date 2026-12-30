"""Process configuration for the SEAN worker sidecar.

All values come from environment variables so the Go parent can control the
sidecar without editing Python. Defaults mirror the Go ``internal/config``.
"""

import os
from dataclasses import dataclass


def _env(key: str, default: str = "") -> str:
    value = os.environ.get(key)
    if value is None:
        return default
    value = value.strip()
    return value if value else default


def _env_int(key: str, default: int) -> int:
    value = _env(key, "")
    if not value:
        return default
    try:
        return int(value)
    except ValueError:
        return default


def _env_float(key: str, default: float) -> float:
    value = _env(key, "")
    if not value:
        return default
    try:
        parsed = float(value)
    except ValueError:
        return default
    return parsed if parsed > 0 else default


def _parse_addr(addr: str):
    """Parse ``SEAN_WORKER_ADDR`` into ``(host, port)``.

    Accepts ``host:port``, ``:port``, or a bare ``port``.
    """
    addr = (addr or "").strip()
    if not addr:
        return "127.0.0.1", 8765
    if ":" in addr:
        host, _, port_s = addr.rpartition(":")
        if not host:
            host = "127.0.0.1"
    else:
        host, port_s = "127.0.0.1", addr
    try:
        port = int(port_s)
    except ValueError:
        port = 8765
    return host, port


@dataclass(frozen=True)
class Settings:
    host: str
    port: int
    data_dir: str
    lancedb_path: str
    embedding_dim: int
    table_name: str = "chunks"
    # Seconds a write waits for the process-local write lock before returning
    # busy (HTTP 503). Longer maintenance runs hold the same lock.
    lock_timeout_seconds: float = 30.0

    @property
    def addr(self) -> str:
        return f"{self.host}:{self.port}"


def load_settings() -> Settings:
    data_dir = _env("SEAN_DATA_DIR", "data")
    host, port = _parse_addr(_env("SEAN_WORKER_ADDR", "127.0.0.1:8765"))
    lancedb_path = _env("LANCEDB_PATH", os.path.join(data_dir, "lancedb"))
    embedding_dim = _env_int("EMBEDDING_DIM", 64)
    if embedding_dim <= 0:
        embedding_dim = 64
    return Settings(
        host=host,
        port=port,
        data_dir=data_dir,
        lancedb_path=lancedb_path,
        embedding_dim=embedding_dim,
        lock_timeout_seconds=_env_float("SEAN_VECTOR_WRITE_LOCK_TIMEOUT", 30.0),
    )
