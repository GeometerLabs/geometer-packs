"""Unit tests for the ADR 004 `gm-strategy/1` JSON-lines protocol runner."""

from __future__ import annotations

from decimal import Decimal
import hashlib
import io
import json
from pathlib import Path
import sys
import unittest

_SDK_ROOT = str(Path(__file__).resolve().parent.parent)
if _SDK_ROOT not in sys.path:
    sys.path.insert(0, _SDK_ROOT)

from geometer_markets import Hold, Strategy, Target, View, run


class SampleCrossStrategy(Strategy):
    universe = ["NSE:NIFTYBEES"]
    every = "5m"
    warmup_bars = 3
    product = "delivery"

    def is_due(self, ts: str, view: View) -> bool:
        return len(view.bars("NSE:NIFTYBEES")) >= 2

    def decide(self, view: View) -> Target | Hold:
        fast = view.sma("NSE:NIFTYBEES", 2)
        slow = view.sma("NSE:NIFTYBEES", 3)
        if fast is None or slow is None:
            return self.hold(reason="warmup")
        qty = 100 if fast > slow else 0
        return self.target(
            {"NSE:NIFTYBEES": qty},
            reason=f"sma2 {fast:.2f} vs sma3 {slow:.2f}",
        )


class FaultyStrategy(Strategy):
    universe = ["NSE:NIFTYBEES"]
    every = "5m"

    def decide(self, view: View) -> Target | Hold:
        if view.open_orders() == 99:
            _ = Decimal("1") / Decimal("0")
        return Target(targets={"NSE:BANKBEES": Decimal("10")})


def _ndjson(messages: list[dict]) -> str:
    return "".join(json.dumps(m, separators=(",", ":")) + "\n" for m in messages)


class TestStrategyProtocol(unittest.TestCase):
    def _sample_session(self) -> list[dict]:
        return [
            {
                "v": "gm-strategy/1",
                "type": "hello",
                "id": 1,
                "mode": "backtest",
                "account_id": "paper-1",
                "strategy_id": "sample_cross",
                "clock_tz": "Asia/Kolkata",
            },
            {
                "v": "gm-strategy/1",
                "type": "market",
                "seq": 1,
                "ts": "2026-04-06T03:45:00.000000000Z",
                "bar": {
                    "instrument": "NSE:NIFTYBEES",
                    "interval": "5m",
                    "open": "250.00",
                    "high": "250.50",
                    "low": "249.50",
                    "close": "250.00",
                    "volume": "10000",
                },
            },
            {
                "v": "gm-strategy/1",
                "type": "due",
                "id": 2,
                "ts": "2026-04-06T03:45:00.000000000Z",
            },
            {
                "v": "gm-strategy/1",
                "type": "decide",
                "id": 3,
                "ts": "2026-04-06T03:45:00.000000000Z",
                "view": {
                    "positions": {"NSE:NIFTYBEES": "0"},
                    "marks": {"NSE:NIFTYBEES": "250.00"},
                    "equity": "100000.00",
                    "cash": "100000.00",
                    "allocation": "100000.00",
                    "open_orders": 0,
                },
            },
            {
                "v": "gm-strategy/1",
                "type": "market",
                "seq": 2,
                "ts": "2026-04-06T03:50:00.000000000Z",
                "bar": {
                    "instrument": "NSE:NIFTYBEES",
                    "interval": "5m",
                    "open": "250.00",
                    "high": "251.50",
                    "low": "250.00",
                    "close": "251.00",
                    "volume": "12000",
                },
            },
            {
                "v": "gm-strategy/1",
                "type": "due",
                "id": 4,
                "ts": "2026-04-06T03:50:00.000000000Z",
            },
            {
                "v": "gm-strategy/1",
                "type": "market",
                "seq": 3,
                "ts": "2026-04-06T03:55:00.000000000Z",
                "bar": {
                    "instrument": "NSE:NIFTYBEES",
                    "interval": "5m",
                    "open": "251.00",
                    "high": "254.00",
                    "low": "251.00",
                    "close": "253.00",
                    "volume": "15000",
                },
            },
            {
                "v": "gm-strategy/1",
                "type": "decide",
                "id": 5,
                "ts": "2026-04-06T03:55:00.000000000Z",
                "view": {
                    "positions": {"NSE:NIFTYBEES": "0"},
                    "marks": {"NSE:NIFTYBEES": "253.00"},
                    "equity": "100000.00",
                    "cash": "100000.00",
                    "allocation": "100000.00",
                    "open_orders": 0,
                },
            },
            {
                "v": "gm-strategy/1",
                "type": "shutdown",
                "id": 6,
                "reason": "market_close",
            },
        ]

    def test_full_protocol_lifecycle(self) -> None:
        inp = io.StringIO(_ndjson(self._sample_session()))
        out = io.StringIO()
        err = io.StringIO()

        rc = run(SampleCrossStrategy, stdin=inp, stdout=out, stderr=err)
        self.assertEqual(rc, 0)
        self.assertEqual(err.getvalue(), "")

        replies = [json.loads(line) for line in out.getvalue().splitlines()]
        self.assertEqual(len(replies), 5)

        self.assertEqual(
            replies[0],
            {
                "v": "gm-strategy/1",
                "type": "hello_ack",
                "id": 1,
                "name": "SampleCrossStrategy",
                "universe": ["NSE:NIFTYBEES"],
                "cadence": "5m",
                "warmup_bars": 3,
            },
        )
        self.assertEqual(replies[1], {"v": "gm-strategy/1", "type": "due_ack", "id": 2, "due": False})
        self.assertEqual(
            replies[2],
            {"v": "gm-strategy/1", "type": "targets", "id": 3, "hold": True, "reason": "warmup"},
        )
        self.assertEqual(replies[3], {"v": "gm-strategy/1", "type": "due_ack", "id": 4, "due": True})
        self.assertEqual(
            replies[4],
            {
                "v": "gm-strategy/1",
                "type": "targets",
                "id": 5,
                "hold": False,
                "targets": {"NSE:NIFTYBEES": "100"},
                "product": "delivery",
                "reason": "sma2 252.00 vs sma3 251.33",
            },
        )

    def test_determinism_identical_digest_across_runs(self) -> None:
        raw = _ndjson(self._sample_session())
        out1 = io.StringIO()
        out2 = io.StringIO()
        self.assertEqual(run(SampleCrossStrategy, stdin=io.StringIO(raw), stdout=out1, stderr=io.StringIO()), 0)
        self.assertEqual(run(SampleCrossStrategy, stdin=io.StringIO(raw), stdout=out2, stderr=io.StringIO()), 0)
        d1 = hashlib.sha256(out1.getvalue().encode("utf-8")).hexdigest()
        d2 = hashlib.sha256(out2.getvalue().encode("utf-8")).hexdigest()
        self.assertEqual(d1, d2)

    def test_version_mismatch_terminates_nonzero(self) -> None:
        inp = io.StringIO(
            json.dumps({"v": "gm-strategy/99", "type": "hello", "id": 1}) + "\n"
        )
        out = io.StringIO()
        err = io.StringIO()
        rc = run(SampleCrossStrategy, stdin=inp, stdout=out, stderr=err)
        self.assertEqual(rc, 1)
        self.assertEqual(out.getvalue(), "")
        self.assertIn("unsupported protocol version", err.getvalue())

    def test_strategy_exception_and_out_of_universe_emit_error_envelopes(self) -> None:
        messages = [
            {"v": "gm-strategy/1", "type": "hello", "id": 1, "mode": "paper"},
            {
                "v": "gm-strategy/1",
                "type": "decide",
                "id": 2,
                "ts": "2026-04-06T03:50:00Z",
                "view": {
                    "positions": {},
                    "marks": {},
                    "equity": "100000",
                    "cash": "100000",
                    "allocation": "100000",
                    "open_orders": 99,
                },
            },
            {
                "v": "gm-strategy/1",
                "type": "decide",
                "id": 3,
                "ts": "2026-04-06T03:55:00Z",
                "view": {
                    "positions": {},
                    "marks": {},
                    "equity": "100000",
                    "cash": "100000",
                    "allocation": "100000",
                    "open_orders": 0,
                },
            },
            {"v": "gm-strategy/1", "type": "shutdown", "id": 4},
        ]
        out = io.StringIO()
        rc = run(FaultyStrategy, stdin=io.StringIO(_ndjson(messages)), stdout=out, stderr=io.StringIO())
        self.assertEqual(rc, 0)
        replies = [json.loads(line) for line in out.getvalue().splitlines()]
        self.assertEqual(replies[1]["type"], "error")
        self.assertEqual(replies[1]["id"], 2)
        self.assertEqual(replies[1]["code"], "indicator_nan")
        self.assertEqual(replies[2]["type"], "error")
        self.assertEqual(replies[2]["id"], 3)
        self.assertEqual(replies[2]["code"], "invalid_decision")
        self.assertIn("outside declared universe", replies[2]["message"])


if __name__ == "__main__":
    unittest.main()
