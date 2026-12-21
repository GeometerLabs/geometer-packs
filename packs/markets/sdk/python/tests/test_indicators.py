"""Unit tests for exact-Decimal indicator calculations in `View`."""

from __future__ import annotations

from decimal import Decimal
from pathlib import Path
import sys
import unittest

_SDK_ROOT = str(Path(__file__).resolve().parent.parent)
if _SDK_ROOT not in sys.path:
    sys.path.insert(0, _SDK_ROOT)

from geometer_markets.decimal_util import format_decimal, parse_wire_decimal, to_decimal
from geometer_markets.strategy import Bar, Tick, View


def _make_bar(idx: int, o: str, h: str, l: str, c: str, vol: str = "1000") -> Bar:
    return Bar(
        instrument="NSE:NIFTYBEES",
        interval="5m",
        ts=f"2026-04-06T03:{45 + idx:02d}:00.000000000Z",
        open=Decimal(o),
        high=Decimal(h),
        low=Decimal(l),
        close=Decimal(c),
        volume=Decimal(vol),
    )


def _make_view(
    bars: list[Bar],
    *,
    marks: dict[str, Decimal] | None = None,
    ticks: dict[str, Tick] | None = None,
    positions: dict[str, Decimal] | None = None,
) -> View:
    return View(
        ts="2026-04-06T04:15:00.000000000Z",
        positions=positions or {"NSE:NIFTYBEES": Decimal("25")},
        marks=marks if marks is not None else {},
        equity=Decimal("100000.50"),
        cash=Decimal("93000.25"),
        allocation=Decimal("100000.00"),
        open_orders=1,
        bars_by_symbol={"NSE:NIFTYBEES": bars},
        ticks_by_symbol=ticks or {},
    )


class TestDecimalUtil(unittest.TestCase):
    def test_format_decimal_canonical(self) -> None:
        self.assertEqual(format_decimal("100.00"), "100")
        self.assertEqual(format_decimal(Decimal("271.500")), "271.5")
        self.assertEqual(format_decimal(Decimal("-0.00")), "0")
        self.assertEqual(format_decimal(0), "0")
        self.assertEqual(format_decimal(-50), "-50")
        self.assertEqual(format_decimal(Decimal("1E-5")), "0.00001")
        self.assertEqual(format_decimal(Decimal("1E+3")), "1000")

    def test_rejects_floats_and_non_finite(self) -> None:
        with self.assertRaises(TypeError):
            to_decimal(1.25)
        with self.assertRaises(ValueError):
            to_decimal(True)
        with self.assertRaises(ValueError):
            to_decimal(Decimal("NaN"))
        with self.assertRaises(ValueError):
            to_decimal(Decimal("Infinity"))
        with self.assertRaises(ValueError):
            parse_wire_decimal(100)
        with self.assertRaises(ValueError):
            parse_wire_decimal("1e2")
        with self.assertRaises(ValueError):
            parse_wire_decimal(" 100")


class TestViewIndicators(unittest.TestCase):
    def setUp(self) -> None:
        self.bars = [
            _make_bar(0, "100", "102", "99", "100"),
            _make_bar(1, "100", "105", "98", "104"),
            _make_bar(2, "104", "108", "103", "106"),
            _make_bar(3, "106", "107", "101", "102"),
            _make_bar(4, "102", "110", "102", "108"),
        ]
        self.view = _make_view(self.bars)

    def test_snapshot_accessors(self) -> None:
        self.assertEqual(self.view.now(), "2026-04-06T04:15:00.000000000Z")
        ist = self.view.now_ist()
        self.assertEqual((ist.hour, ist.minute), (9, 45))
        self.assertEqual(self.view.equity(), Decimal("100000.50"))
        self.assertEqual(self.view.cash(), Decimal("93000.25"))
        self.assertEqual(self.view.allocation(), Decimal("100000.00"))
        self.assertEqual(self.view.open_orders(), 1)
        self.assertEqual(self.view.position("NSE:NIFTYBEES"), Decimal("25"))
        self.assertEqual(self.view.position("NSE:BANKBEES"), Decimal("0"))

    def test_last_precedence(self) -> None:
        # Falls back to last bar close when marks and ticks absent.
        self.assertEqual(self.view.last("NSE:NIFTYBEES"), Decimal("108"))
        self.assertIsNone(self.view.last("NSE:BANKBEES"))

        tick = Tick(instrument="NSE:NIFTYBEES", ts="2026-04-06T04:15:00Z", ltp=Decimal("109.25"))
        v_tick = _make_view(self.bars, ticks={"NSE:NIFTYBEES": tick})
        self.assertEqual(v_tick.last("NSE:NIFTYBEES"), Decimal("109.25"))

        v_mark = _make_view(
            self.bars,
            marks={"NSE:NIFTYBEES": Decimal("110.50")},
            ticks={"NSE:NIFTYBEES": tick},
        )
        self.assertEqual(v_mark.last("NSE:NIFTYBEES"), Decimal("110.50"))

    def test_sma(self) -> None:
        # Last 3 closes: 106, 102, 108 -> sum 316 / 3
        expected = Decimal("316") / Decimal("3")
        self.assertEqual(self.view.sma("NSE:NIFTYBEES", 3), expected)
        self.assertEqual(self.view.sma("NSE:NIFTYBEES", 5), Decimal("104"))
        self.assertIsNone(self.view.sma("NSE:NIFTYBEES", 6))
        with self.assertRaises(ValueError):
            self.view.sma("NSE:NIFTYBEES", 0)

    def test_ema(self) -> None:
        # Period 3: seed SMA(100, 104, 106) = 310/3; alpha = 2/4 = 0.5
        seed = Decimal("310") / Decimal("3")
        step1 = Decimal("0.5") * Decimal("102") + Decimal("0.5") * seed
        step2 = Decimal("0.5") * Decimal("108") + Decimal("0.5") * step1
        self.assertEqual(self.view.ema("NSE:NIFTYBEES", 3), step2)
        self.assertIsNone(self.view.ema("NSE:NIFTYBEES", 6))

    def test_highest_and_lowest(self) -> None:
        self.assertEqual(self.view.highest("NSE:NIFTYBEES", 3), Decimal("110"))
        self.assertEqual(self.view.lowest("NSE:NIFTYBEES", 3), Decimal("101"))
        self.assertEqual(self.view.lowest("NSE:NIFTYBEES", 5), Decimal("98"))
        self.assertIsNone(self.view.highest("NSE:NIFTYBEES", 6))
        self.assertIsNone(self.view.lowest("NSE:NIFTYBEES", 6))

    def test_pct_change(self) -> None:
        # Over 4 bars: (108 - 100) / 100 = 0.08
        self.assertEqual(self.view.pct_change("NSE:NIFTYBEES", 4), Decimal("0.08"))
        # Over 1 bar: (108 - 102) / 102 = 6/102
        self.assertEqual(
            self.view.pct_change("NSE:NIFTYBEES", 1),
            Decimal("6") / Decimal("102"),
        )
        self.assertIsNone(self.view.pct_change("NSE:NIFTYBEES", 5))

    def test_atr(self) -> None:
        # True ranges for bars[1..4]:
        # bar1 (prev 100): max(105-98=7, |105-100|=5, |98-100|=2) = 7
        # bar2 (prev 104): max(108-103=5, |108-104|=4, |103-104|=1) = 5
        # bar3 (prev 106): max(107-101=6, |107-106|=1, |101-106|=5) = 6
        # bar4 (prev 102): max(110-102=8, |110-102|=8, |102-102|=0) = 8
        # ATR(2): seed = (7 + 5) / 2 = 6
        # after bar3: (6*1 + 6)/2 = 6
        # after bar4: (6*1 + 8)/2 = 7
        self.assertEqual(self.view.atr("NSE:NIFTYBEES", 2), Decimal("7"))
        self.assertEqual(self.view.atr("NSE:NIFTYBEES", 4), Decimal("6.5"))
        self.assertIsNone(self.view.atr("NSE:NIFTYBEES", 5))


if __name__ == "__main__":
    unittest.main()
