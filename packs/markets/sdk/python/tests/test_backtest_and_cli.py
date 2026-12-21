"""Unit tests for `geometer_markets.backtest` and `geometer_markets.cli`."""

from __future__ import annotations

import json
import os
from pathlib import Path
import stat
import sys
import tempfile
import unittest

_SDK_ROOT = str(Path(__file__).resolve().parent.parent)
if _SDK_ROOT not in sys.path:
    sys.path.insert(0, _SDK_ROOT)

from geometer_markets.backtest import run_backtest
from geometer_markets.cli import BINARY_ENV_VAR, locate_binary, main


def _write_fake_binary(path: Path) -> None:
    script = (
        f"#!{sys.executable}\n"
        "import json, sys\n"
        "args = sys.argv[1:]\n"
        "if args and args[0] == 'backtest':\n"
        "    print(json.dumps({'digest': 'abc123def456', 'bars': 10, 'args': args}))\n"
        "    sys.exit(0)\n"
        "if args and args[0] == 'fail':\n"
        "    sys.stderr.write('simulated failure\\n')\n"
        "    sys.exit(2)\n"
        "print(json.dumps({'ok': True, 'args': args}))\n"
    )
    path.write_text(script, encoding="utf-8")
    path.chmod(path.stat().st_mode | stat.S_IXUSR)


class TestBacktestAndCLI(unittest.TestCase):
    def test_locate_binary_and_cli_main(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            fake_bin = Path(tmp) / "geometer-markets"
            _write_fake_binary(fake_bin)

            resolved = locate_binary(str(fake_bin))
            self.assertEqual(resolved, str(fake_bin))

            prev = os.environ.get(BINARY_ENV_VAR)
            os.environ[BINARY_ENV_VAR] = str(fake_bin)
            try:
                self.assertEqual(locate_binary(), str(fake_bin))
                self.assertEqual(main(["version"]), 0)
                self.assertEqual(main(["fail"]), 2)
            finally:
                if prev is None:
                    os.environ.pop(BINARY_ENV_VAR, None)
                else:
                    os.environ[BINARY_ENV_VAR] = prev

    def test_run_backtest_deterministic_summary(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            tmp_dir = Path(tmp)
            fake_bin = tmp_dir / "geometer-markets"
            _write_fake_binary(fake_bin)

            strat = tmp_dir / "strat.py"
            data = tmp_dir / "data.jsonl"
            limits = tmp_dir / "limits.json"
            strat.write_text("# stub\n", encoding="utf-8")
            data.write_text("{}\n", encoding="utf-8")
            limits.write_text("{}\n", encoding="utf-8")

            res1 = run_backtest(strat, data, limits, binary=str(fake_bin))
            res2 = run_backtest(strat, data, limits, binary=str(fake_bin))
            self.assertEqual(res1.digest, "abc123def456")
            self.assertEqual(res1.digest, res2.digest)
            self.assertEqual(res1.summary["bars"], 10)
            self.assertEqual(res1.returncode, 0)

    def test_run_backtest_missing_input_file(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            tmp_dir = Path(tmp)
            fake_bin = tmp_dir / "geometer-markets"
            _write_fake_binary(fake_bin)
            with self.assertRaises(FileNotFoundError):
                run_backtest(
                    tmp_dir / "missing.py",
                    tmp_dir / "missing.jsonl",
                    tmp_dir / "missing.json",
                    binary=str(fake_bin),
                )


if __name__ == "__main__":
    unittest.main()
