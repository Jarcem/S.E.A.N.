"""Docling-backed document parsing.

All file formats (PDF, images, Office, audio, ...) are handed to Docling's
``DocumentConverter``; this module does no format sniffing itself, matching
the Go parent's contract. The converter is imported lazily so the worker can
still serve ``/health`` (and report a clean error on ``/parse``) when docling
is not installed.
"""

import mimetypes
import os
from typing import Any, Dict


class ParseError(RuntimeError):
    """Raised when a document cannot be parsed."""


def guess_mime(path: str, content_type: str = "") -> str:
    if content_type:
        return content_type
    mime, _ = mimetypes.guess_type(path)
    return mime or "application/octet-stream"


def _page_locator(page: Any, page_no: int) -> Dict[str, Any]:
    locator: Dict[str, Any] = {"page": int(page_no)}
    try:
        size = getattr(page, "size", None)
        if size is not None:
            w = getattr(size, "width", None)
            h = getattr(size, "height", None)
            if w is not None:
                locator["page_width"] = float(w)
            if h is not None:
                locator["page_height"] = float(h)
    except Exception:
        pass
    return locator


def _page_text(page: Any) -> str:
    for method in ("export_to_markdown", "export_to_text"):
        fn = getattr(page, method, None)
        if fn is None:
            continue
        try:
            text = fn()
        except Exception:
            continue
        if text:
            return str(text)
    return ""


def _document_metadata(doc: Any, path: str, mime: str, page_count: int) -> Dict[str, Any]:
    meta: Dict[str, Any] = {
        "source": path,
        "mime": mime,
        "page_count": page_count,
    }
    for attr in ("name", "filename"):
        try:
            value = getattr(doc, attr, None)
            if value:
                meta[attr] = str(value)
        except Exception:
            pass
    return meta


def parse_document(path: str, content_type: str = "") -> Dict[str, Any]:
    """Parse ``path`` with Docling.

    Returns ``{"mime", "text", "items", "metadata"}`` where ``text`` is the
    whole-document markdown and ``items`` carries one entry per page with its
    own text and a ``locator``.
    """
    if not path or not os.path.isfile(path):
        raise ParseError(f"file not found: {path!r}")

    try:
        from docling.document_converter import DocumentConverter
    except Exception as exc:
        raise ParseError(
            "docling is not installed; install requirements.txt and restart the worker"
        ) from exc

    mime = guess_mime(path, content_type)

    converter = DocumentConverter()
    result = converter.convert(path)
    doc = result.document

    text = ""
    try:
        text = doc.export_to_markdown() or ""
    except Exception:
        text = ""

    items = []
    pages = getattr(doc, "pages", None)
    if pages:
        page_items = getattr(pages, "items", None)
        if callable(page_items):
            iterable = page_items()
        else:
            iterable = pages
        for page_no, page in iterable:
            page_text = _page_text(page)
            items.append({
                "page": int(page_no),
                "text": page_text,
                "locator": _page_locator(page, page_no),
            })

    # Fallback: some inputs (e.g. plain text) yield markdown but no pages.
    if not items and text:
        items.append({"page": 0, "text": text, "locator": {"page": 0}})

    return {
        "mime": mime,
        "text": text,
        "items": items,
        "metadata": _document_metadata(doc, path, mime, len(items)),
    }
