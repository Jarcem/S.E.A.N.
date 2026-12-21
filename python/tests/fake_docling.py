"""Install a fake ``docling`` package so tests exercise /parse without the

real (heavy) Docling dependency. The real implementation path is identical;
only the converter object is swapped in.
"""

import sys
import types


def install_fake_docling(pages=None):
    if pages is None:
        pages = [
            (1, "# Page one\n\nhello world"),
            (2, "# Page two\n\ngoodbye moon"),
        ]

    class _Size:
        def __init__(self):
            self.width = 612.0
            self.height = 792.0

    class FakePage:
        def __init__(self, number, text):
            self.number = number
            self._text = text
            self.size = _Size()

        def export_to_markdown(self):
            return self._text

        def export_to_text(self):
            return self._text

    class FakeDocument:
        name = "sample.pdf"

        def __init__(self):
            self.pages = {n: FakePage(n, t) for n, t in pages}

        def export_to_markdown(self):
            return "\n\n".join(p._text for p in self.pages.values())

    class FakeResult:
        def __init__(self):
            self.document = FakeDocument()

    class FakeConverter:
        def __init__(self):
            pass

        def convert(self, path):
            return FakeResult()

    pkg = types.ModuleType("docling")
    pkg.__path__ = []
    converter_module = types.ModuleType("docling.document_converter")
    converter_module.DocumentConverter = FakeConverter
    pkg.document_converter = converter_module
    sys.modules["docling"] = pkg
    sys.modules["docling.document_converter"] = converter_module
