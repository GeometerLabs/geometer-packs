# code example, not a recommendation
"""White-box opening-range breakout example on NSE:NIFTYBEES.

Purpose: demonstrate session-aware deterministic timestamps (`view.now_ist()`)
and intraday flattening ahead of broker square-off cut-off on an index ETF.
"""

from __future__ import annotations

from datetime import date, time
from decimal import Decimal

from geometer_markets import Bar, Hold, Strategy, Target, View, run


class OpeningRangeBreakout(Strategy):
    """Tracks the first 15 minutes (09:15-09:30 IST) and compares later closes."""

    universe = ["NSE:NIFTYBEES"]
    every = "5m"
    warmup_bars = 3
    product = "intraday"

    range_end_ist = time(9, 30)
    flatten_ist = time(15, 10)
    unit_qty = 50

    def __init__(self) -> None:
        super().__init__()
        self._session_date: date | None = None
        self._or_high: Decimal | None = None
        self._or_low: Decimal | None = None

    def _reset_if_new_day(self, session_day: date) -> None:
        if self._session_date != session_day:
            self._session_date = session_day
            self._or_high = None
            self._or_low = None

    def on_bar(self, bar: Bar) -> None:
        # Update opening range strictly from incoming engine bar timestamps.
        if bar.instrument != self.universe[0]:
            return
        from geometer_markets.strategy import IST_TZ, parse_rfc3339

        dt_ist = parse_rfc3339(bar.ts).astimezone(IST_TZ)
        self._reset_if_new_day(dt_ist.date())
        if dt_ist.time() < self.range_end_ist:
            self._or_high = bar.high if self._or_high is None else max(self._or_high, bar.high)
            self._or_low = bar.low if self._or_low is None else min(self._or_low, bar.low)

    def decide(self, view: View) -> Target | Hold:
        symbol = self.universe[0]
        dt_ist = view.now_ist()
        self._reset_if_new_day(dt_ist.date())

        if dt_ist.time() >= self.flatten_ist:
            return self.target({symbol: 0}, reason="intraday flatten before cut-off")

        if dt_ist.time() < self.range_end_ist or self._or_high is None or self._or_low is None:
            return self.hold(reason="forming opening range")

        last_price = view.last(symbol)
        if last_price is None:
            return self.hold(reason="no price available")

        if last_price > self._or_high:
            return self.target(
                {symbol: self.unit_qty},
                reason=f"last {last_price:.2f} above opening high {self._or_high:.2f}",
            )
        if last_price < self._or_low:
            return self.target(
                {symbol: -self.unit_qty},
                reason=f"last {last_price:.2f} below opening low {self._or_low:.2f}",
            )
        return self.hold(
            reason=f"inside opening range [{self._or_low:.2f}, {self._or_high:.2f}]"
        )


if __name__ == "__main__":
    raise SystemExit(run(OpeningRangeBreakout))
