"""Unit test package for the Geometer Markets Python SDK."""

from pathlib import Path
import sys

_SDK_ROOT = str(Path(__file__).resolve().parent.parent)
if _SDK_ROOT not in sys.path:
    sys.path.insert(0, _SDK_ROOT)
