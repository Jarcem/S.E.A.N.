import os
import sys

HERE = os.path.dirname(os.path.abspath(__file__))
PYTHON_DIR = os.path.dirname(HERE)
for _d in (PYTHON_DIR, HERE):
    if _d not in sys.path:
        sys.path.insert(0, _d)
