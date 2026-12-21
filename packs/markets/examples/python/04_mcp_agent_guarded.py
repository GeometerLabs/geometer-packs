# code example, not a recommendation
"""White-box AI-agent boundary example operating strictly through Order Guard.

Purpose: demonstrate how an AI agent or MCP client connects to Geometer Markets
with a scoped local key (`gm_paper_...`), enforces tools-only refusal on any
trade-idea prompt, inspects limits and statutory charges before acting, and
cannot bypass guard caps or re-arm a stop switch.
"""

from __future__ import annotations

import re
from typing import Any

from geometer_markets import (
    GuardClient,
    Hold,
    RefusedError,
    Strategy,
    Target,
    View,
    run,
)

# Narrow pattern illustrating the tools-only refusal boundary (Product Section 9a Rule 4).
# An agent connected to Geometer Markets helps with limits, charge previews, and
# user-defined execution mechanics only — never trade ideas or stock picks.
_DISALLOWED_PROMPT_RE = re.compile(
    r"(?i)\b(which\s+stock|what\s+to\s+buy|stock\s+pick|trade\s+idea|how\s+many\s+lots|sure\s+thing|entry\s+idea)\b"
)


def check_tools_only_prompt(user_prompt: str) -> str | None:
    """Return a refusal message if a prompt asks for trade ideas or sizing."""
    if _DISALLOWED_PROMPT_RE.search(user_prompt):
        return (
            "Refused: Geometer Markets is a self-hosted execution and risk-limit "
            "tool only. It does not select securities, strategies, or position sizes."
        )
    return None


class GuardedAgentBridge(Strategy):
    """Strategy-protocol bridge that stays flat unless an explicit user target is loaded."""

    universe = ["NSE:NIFTYBEES"]
    every = "5m"
    warmup_bars = 1
    product = "delivery"

    def __init__(self, *, authorized_qty: int = 0) -> None:
        super().__init__()
        self._authorized_qty = authorized_qty

    def decide(self, view: View) -> Target | Hold:
        symbol = self.universe[0]
        last_price = view.last(symbol)
        if last_price is None:
            return self.hold(reason="waiting for index ETF mark")
        if self._authorized_qty == 0:
            return self.hold(reason="no explicit user-authorized target quantity")
        return self.target(
            {symbol: self._authorized_qty},
            reason=f"applying explicit user-authorized qty {self._authorized_qty}",
        )


def run_guarded_agent_workflow(
    client: GuardClient,
    *,
    account_id: str,
    strategy_id: str,
    user_prompt: str,
) -> dict[str, Any]:
    """Execute one bounded agent check through the local Order Guard.

    1. Refuses any prompt asking for trade ideas before touching the guard.
    2. Reads active read-only risk limits and previews itemized charges on
       `NSE:NIFTYBEES`.
    3. Submits an intentionally oversized order to show that the Order Guard
       enforces `order_notional_cap` independently of the agent.
    4. Engages a strategy-scoped `no_new_risk` stop switch (re-arming remains
       strictly human-only via `geometer-markets kill`).
    """
    refusal = check_tools_only_prompt(user_prompt)
    if refusal is not None:
        return {"status": "refused_tools_only", "message": refusal}

    active_limits = client.limits(account_id=account_id)
    preview = client.preview_charges(
        account_id=account_id,
        strategy_id=strategy_id,
        instrument="NSE:NIFTYBEES",
        side="buy",
        order_type="limit",
        product="delivery",
        quantity=10,
        price="250.00",
    )

    guard_refusal: dict[str, str] | None = None
    try:
        client.place_order(
            client_order_id="agent_oversize_demo_01",
            account_id=account_id,
            strategy_id=strategy_id,
            instrument="NSE:NIFTYBEES",
            side="buy",
            order_type="limit",
            product="delivery",
            quantity=100000,
            price="250.00",
            reason="demonstrating external guard cap",
        )
    except RefusedError as exc:
        guard_refusal = {
            "code": exc.code,
            "limit": exc.limit,
            "decision_id": exc.decision_id,
            "message": exc.message,
        }

    stop_reply = client.engage_stop(
        scope="strategy",
        mode="no_new_risk",
        account_id=account_id,
        target=strategy_id,
        reason="agent self-pause after limit breach demo",
    )
    return {
        "status": "ok",
        "limits": active_limits,
        "charge_preview": preview,
        "oversize_refusal": guard_refusal,
        "stop_engaged": stop_reply,
    }


if __name__ == "__main__":
    raise SystemExit(run(GuardedAgentBridge))
