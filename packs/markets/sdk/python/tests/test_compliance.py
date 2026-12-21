"""Compliance tests enforcing Product Section 9a across `sdk/python` and `examples`."""

from __future__ import annotations

import json
from pathlib import Path
import re
import unittest

_REPO_ROOT = Path(__file__).resolve().parents[3]
_EXAMPLES_DIR = _REPO_ROOT / "examples"
_DATA_DIR = _EXAMPLES_DIR / "data"
_PY_EXAMPLES_DIR = _EXAMPLES_DIR / "python"
_GO_EXAMPLES_DIR = _EXAMPLES_DIR / "go"

# Allowed instruments in bundled examples: index ETFs, index derivatives, or synthetic symbols.
_ALLOWED_INSTRUMENT_RE = re.compile(
    r"^(?:NSE:(?:NIFTYBEES|BANKBEES)|NFO:(?:NIFTY|BANKNIFTY)[A-Z0-9]+|SYNTH:[A-Z0-9_]+|SYN:[A-Z0-9_]+)$"
)

# Common named individual NSE stocks that must never appear in examples.
_BANNED_SINGLE_STOCKS = (
    "RELIANCE",
    "TCS",
    "INFY",
    "HDFCBANK",
    "ICICIBANK",
    "SBIN",
    "ITC",
    "TATAMOTORS",
    "ADANIENT",
    "BAJFINANCE",
)

_MANDATORY_DISCLAIMER = "code example, not a recommendation"


class TestToolsOnlyCompliance(unittest.TestCase):
    def test_python_examples_exist_and_carry_mandatory_header(self) -> None:
        py_files = sorted(_PY_EXAMPLES_DIR.glob("*.py"))
        self.assertGreaterEqual(len(py_files), 4, "expected at least four Python examples")
        for path in py_files:
            text = path.read_text(encoding="utf-8")
            first_lines = "\n".join(text.splitlines()[:5]).lower()
            self.assertIn(
                _MANDATORY_DISCLAIMER,
                first_lines,
                f"{path.name} missing mandatory header disclaimer",
            )
            for ticker in _BANNED_SINGLE_STOCKS:
                self.assertIsNone(
                    re.search(rf"\b{ticker}\b", text.upper()),
                    f"{path.name} references banned single-stock ticker {ticker}",
                )

    def test_go_examples_exist_and_carry_mandatory_header(self) -> None:
        go_files = sorted(_GO_EXAMPLES_DIR.glob("*/*.go"))
        self.assertGreaterEqual(len(go_files), 4, "expected at least four Go examples")
        for path in go_files:
            text = path.read_text(encoding="utf-8")
            first_lines = "\n".join(text.splitlines()[:5]).lower()
            self.assertIn(
                _MANDATORY_DISCLAIMER,
                first_lines,
                f"{path} missing mandatory header disclaimer",
            )
            for ticker in _BANNED_SINGLE_STOCKS:
                self.assertIsNone(
                    re.search(rf"\b{ticker}\b", text.upper()),
                    f"{path} references banned single-stock ticker {ticker}",
                )

    def test_bundled_data_is_strictly_synthetic_and_index_only(self) -> None:
        data_files = sorted(_DATA_DIR.glob("*.jsonl"))
        self.assertGreaterEqual(len(data_files), 2, "expected synthetic data files")
        for path in data_files:
            lines = [ln for ln in path.read_text(encoding="utf-8").splitlines() if ln.strip()]
            self.assertGreater(len(lines), 0, f"{path.name} is empty")
            for idx, line in enumerate(lines, start=1):
                row = json.loads(line)
                self.assertIs(
                    row.get("synthetic"),
                    True,
                    f"{path.name}:{idx} missing synthetic=true flag",
                )
                bar = row.get("bar", {})
                inst = bar.get("instrument", "")
                self.assertRegex(
                    inst,
                    _ALLOWED_INSTRUMENT_RE,
                    f"{path.name}:{idx} uses non-whitelisted instrument {inst!r}",
                )

    def test_pyproject_has_zero_runtime_dependencies_and_apache_license(self) -> None:
        pyproject = (_REPO_ROOT / "sdk" / "python" / "pyproject.toml").read_text(encoding="utf-8")
        self.assertIn('license = "Apache-2.0"', pyproject)
        self.assertIn("dependencies = []", pyproject)


if __name__ == "__main__":
    unittest.main()
