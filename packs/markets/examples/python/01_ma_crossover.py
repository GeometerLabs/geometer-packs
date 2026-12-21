# code example, not a recommendation
"""White-box moving-average crossover example on NSE:NIFTYBEES.

Purpose: demonstrate the minimal `geometer_markets.Strategy` shape speaking
the ADR 004 `gm-strategy/1` JSON-lines protocol over stdin and stdout.
Runs unchanged under `geometer-markets backtest`, `paper`, and `run`.
"""

from __future__ import annotations

from geometer_markets import Hold, Strategy, Target, View, run


class CrossOver(Strategy):
    """Simple moving-average crossover on the NSE:NIFTYBEES index ETF."""

    universe = ["NSE:NIFTYBEES"]
    every = "5m"
    warmup_bars = 50
    product = "delivery"

    fast_period = 20
    slow_period = 50
    target_qty = 100

    def decide(self, view: View) -> Target | Hold:
        symbol = self.universe[0]
        fast = view.sma(symbol, self.fast_period)
        slow = view.sma(symbol, self.slow_period)
        if fast is None or slow is None:
            return self.hold(reason="waiting for moving-average warmup bars")

        qty = self.target_qty if fast > slow else 0
        return self.target(
            {symbol: qty},
            reason=f"sma{self.fast_period} {fast:.2f} vs sma{self.slow_period} {slow:.2f}",
        )


if __name__ == "__main__":
    raise SystemExit(run(CrossOver))
