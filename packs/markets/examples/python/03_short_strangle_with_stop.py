# code example, not a recommendation
"""White-box index options structure illustrating `option_worst_case` checks.

Purpose: show how Geometer Markets' Order Guard checks worst-case exposure on
index option positions (`NFO:NIFTY26DEC25000CE` and `NFO:NIFTY26DEC25000PE`).
  - An unhedged short strangle has unbounded upside risk and is refused by the
    guard with `code == "option_worst_case"` unless explicitly permitted.
  - Pairing short strikes with protective outer wings (`25500CE` and `24500PE`)
    caps worst-case exposure and adds a combined-premium stop threshold.
"""

from __future__ import annotations

from decimal import Decimal

from geometer_markets import (
    GuardClient,
    Hold,
    RefusedError,
    Strategy,
    Target,
    View,
    run,
)

SHORT_CE = "NFO:NIFTY26DEC25000CE"
SHORT_PE = "NFO:NIFTY26DEC25000PE"
WING_CE = "NFO:NIFTY26DEC25500CE"
WING_PE = "NFO:NIFTY26DEC24500PE"


class IndexOptionStructure(Strategy):
    """Defined-risk four-leg index option structure with a combined premium stop."""

    universe = [SHORT_CE, SHORT_PE, WING_CE, WING_PE]
    every = "5m"
    warmup_bars = 1
    product = "intraday"

    lot_qty = 75
    stop_multiplier = Decimal("1.8")

    def __init__(self, *, hedged: bool = True) -> None:
        super().__init__()
        self.hedged = hedged
        self._entry_combined: Decimal | None = None
        self._stopped = False

    def _flat_targets(self) -> dict[str, int]:
        return {sym: 0 for sym in self.universe}

    def decide(self, view: View) -> Target | Hold:
        ce_price = view.last(SHORT_CE)
        pe_price = view.last(SHORT_PE)
        if ce_price is None or pe_price is None:
            return self.hold(reason="waiting for index option quotes")

        if self._stopped:
            return self.hold(reason="premium stop already triggered for session")

        combined = ce_price + pe_price
        if self._entry_combined is None:
            self._entry_combined = combined
            legs: dict[str, int] = {
                SHORT_CE: -self.lot_qty,
                SHORT_PE: -self.lot_qty,
            }
            if self.hedged:
                # Protective outer wings bound worst-case risk for `option_worst_case`.
                legs[WING_CE] = self.lot_qty
                legs[WING_PE] = self.lot_qty
            label = "hedged iron condor" if self.hedged else "unhedged strangle"
            return self.target(
                legs,
                reason=f"enter {label} at combined premium {combined:.2f}",
            )

        stop_level = self._entry_combined * self.stop_multiplier
        if combined >= stop_level:
            self._stopped = True
            return self.target(
                self._flat_targets(),
                reason=f"combined premium {combined:.2f} breached stop {stop_level:.2f}",
            )

        return self.hold(
            reason=f"holding structure; combined {combined:.2f} below stop {stop_level:.2f}"
        )


def demonstrate_guard_option_check(
    client: GuardClient,
    *,
    account_id: str,
    strategy_id: str,
) -> str:
    """Illustrate how the Order Guard refuses an unhedged short option leg.

    Submits a single short CE order without protective wings. Under default
    limits (`allow_naked_short_options: false`), the guard refuses the order
    with `RefusedError(code="option_worst_case")` before anything reaches the
    broker.
    """
    try:
        client.place_order(
            client_order_id="demo_naked_ce_01",
            account_id=account_id,
            strategy_id=strategy_id,
            instrument=SHORT_CE,
            side="sell",
            order_type="limit",
            product="intraday",
            quantity=75,
            price="120.00",
            reason="unhedged short option check demo",
        )
    except RefusedError as exc:
        return f"refused by guard: code={exc.code} limit={exc.limit} decision_id={exc.decision_id}"
    return "accepted (naked short options explicitly enabled in limits.json)"


if __name__ == "__main__":
    raise SystemExit(run(IndexOptionStructure))
