"""Geometer Markets Python SDK.

Provides the deterministic `gm-strategy/1` strategy interface, exact-Decimal
indicator views, pure-stdlib Order Guard HTTP client, and backtest helper.
"""

from .backtest import BacktestResult, run_backtest
from .guard import (
    DEFAULT_GUARD_URL,
    GuardClient,
    GuardError,
    IdempotencyConflictError,
    OutcomeUnknownError,
    RateLimitError,
    RefusedError,
    UnauthorizedError,
)
from .strategy import (
    PROTOCOL_VERSION,
    Bar,
    Hold,
    Strategy,
    Target,
    Tick,
    View,
    run,
)

__version__ = "0.1.0"

__all__ = [
    "__version__",
    "PROTOCOL_VERSION",
    "DEFAULT_GUARD_URL",
    "Bar",
    "Tick",
    "View",
    "Target",
    "Hold",
    "Strategy",
    "run",
    "GuardClient",
    "GuardError",
    "RefusedError",
    "UnauthorizedError",
    "IdempotencyConflictError",
    "RateLimitError",
    "OutcomeUnknownError",
    "BacktestResult",
    "run_backtest",
]
