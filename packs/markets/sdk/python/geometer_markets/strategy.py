"""Deterministic strategy base class, indicators, and gm-strategy/1 runner.

Purpose: implement ADR 004 (`gm-strategy/1`) JSON-lines IPC over stdin and
stdout so Python strategies run on the same Geometer Markets Go engine across
backtest, paper, and live modes without wall-clock or float nondeterminism.
"""

from __future__ import annotations

from collections import deque
from dataclasses import dataclass
from datetime import datetime, timedelta, timezone
from decimal import Decimal
import json
import sys
from typing import Any, Mapping, Sequence, TextIO, Type, Union

from .decimal_util import DecimalLike, format_decimal, parse_wire_decimal, to_decimal

PROTOCOL_VERSION = "gm-strategy/1"
MAX_LINE_BYTES = 4 * 1024 * 1024  # 4 MiB per ADR 004 Section 1

# Fixed UTC+05:30 offset for India Standard Time (no OS tzdata dependency).
IST_TZ = timezone(timedelta(hours=5, minutes=30), name="IST")

_VALID_PRODUCTS = frozenset({"intraday", "delivery", "carry"})


@dataclass(frozen=True)
class Bar:
    """Single OHLCV bar delivered by the engine over `market` messages."""

    instrument: str
    interval: str
    ts: str
    open: Decimal
    high: Decimal
    low: Decimal
    close: Decimal
    volume: Decimal


@dataclass(frozen=True)
class Tick:
    """Single quote/tick update delivered by the engine over `market` messages."""

    instrument: str
    ts: str
    ltp: Decimal
    bid: Decimal | None = None
    ask: Decimal | None = None
    volume: Decimal | None = None


@dataclass(frozen=True)
class Target:
    """Desired signed target positions per instrument for one `decide` step."""

    targets: dict[str, Decimal]
    product: str = "delivery"
    reason: str = ""

    def __post_init__(self) -> None:
        if self.product not in _VALID_PRODUCTS:
            raise ValueError(
                f"product must be one of {sorted(_VALID_PRODUCTS)}, got {self.product!r}"
            )
        normalized: dict[str, Decimal] = {}
        for symbol, qty in self.targets.items():
            if not isinstance(symbol, str) or not symbol:
                raise ValueError(f"invalid instrument key: {symbol!r}")
            normalized[symbol] = to_decimal(qty, field=f"targets[{symbol!r}]")
        object.__setattr__(self, "targets", normalized)
        if not isinstance(self.reason, str):
            raise TypeError("reason must be a str")

    def to_wire(self, req_id: int) -> dict[str, Any]:
        """Encode this target decision as an ADR 004 `targets` envelope."""
        wire_targets = {
            sym: format_decimal(self.targets[sym], field=f"targets[{sym!r}]")
            for sym in sorted(self.targets)
        }
        payload: dict[str, Any] = {
            "v": PROTOCOL_VERSION,
            "type": "targets",
            "id": req_id,
            "hold": False,
            "targets": wire_targets,
            "product": self.product,
        }
        if self.reason:
            payload["reason"] = self.reason
        return payload


@dataclass(frozen=True)
class Hold:
    """Explicit no-change decision for one `decide` step."""

    reason: str = ""

    def __post_init__(self) -> None:
        if not isinstance(self.reason, str):
            raise TypeError("reason must be a str")

    def to_wire(self, req_id: int) -> dict[str, Any]:
        """Encode this hold decision as an ADR 004 `targets` envelope."""
        payload: dict[str, Any] = {
            "v": PROTOCOL_VERSION,
            "type": "targets",
            "id": req_id,
            "hold": True,
        }
        if self.reason:
            payload["reason"] = self.reason
        return payload


Decision = Union[Target, Hold]


def parse_rfc3339(ts: str) -> datetime:
    """Parse an RFC 3339 timestamp string deterministically into a UTC datetime."""
    if not isinstance(ts, str) or not ts:
        raise ValueError(f"timestamp must be a non-empty string, got {ts!r}")
    normalized = ts[:-1] + "+00:00" if ts.endswith("Z") else ts
    # Python's datetime.fromisoformat supports up to microsecond precision;
    # truncate sub-microsecond nanoseconds deterministically if present.
    if "." in normalized:
        head, tail = normalized.split(".", 1)
        tz_idx = -1
        for sep in ("+", "-"):
            idx = tail.find(sep)
            if idx != -1 and (tz_idx == -1 or idx < tz_idx):
                tz_idx = idx
        if tz_idx != -1:
            frac = tail[:tz_idx]
            tz_part = tail[tz_idx:]
        else:
            frac = tail
            tz_part = ""
        if len(frac) > 6:
            frac = frac[:6]
        normalized = f"{head}.{frac}{tz_part}"
    dt = datetime.fromisoformat(normalized)
    if dt.tzinfo is None:
        dt = dt.replace(tzinfo=timezone.utc)
    return dt


class View:
    """Deterministic read-only snapshot supplied to `Strategy.decide`.

    All data comes strictly from engine `market` and `decide` messages so
    backtest, paper, and live modes compute identical exact-Decimal values.
    """

    def __init__(
        self,
        *,
        ts: str,
        positions: Mapping[str, Decimal],
        marks: Mapping[str, Decimal],
        equity: Decimal,
        cash: Decimal,
        allocation: Decimal,
        open_orders: int,
        bars_by_symbol: Mapping[str, Sequence[Bar]],
        ticks_by_symbol: Mapping[str, Tick],
    ) -> None:
        self._ts = ts
        self._positions = dict(positions)
        self._marks = dict(marks)
        self._equity = equity
        self._cash = cash
        self._allocation = allocation
        self._open_orders = open_orders
        self._bars = {sym: tuple(seq) for sym, seq in bars_by_symbol.items()}
        self._ticks = dict(ticks_by_symbol)

    def now(self) -> str:
        """Current engine timestamp string (RFC 3339)."""
        return self._ts

    def now_utc(self) -> datetime:
        """Current engine timestamp parsed as a UTC-aware datetime."""
        return parse_rfc3339(self._ts).astimezone(timezone.utc)

    def now_ist(self) -> datetime:
        """Current engine timestamp converted to fixed UTC+05:30 (IST)."""
        return parse_rfc3339(self._ts).astimezone(IST_TZ)

    def equity(self) -> Decimal:
        """Current account or strategy equity from the engine snapshot."""
        return self._equity

    def cash(self) -> Decimal:
        """Current available cash from the engine snapshot."""
        return self._cash

    def allocation(self) -> Decimal:
        """Current strategy capital allocation from the engine snapshot."""
        return self._allocation

    def open_orders(self) -> int:
        """Count of open orders from the engine snapshot."""
        return self._open_orders

    def position(self, symbol: str) -> Decimal:
        """Signed quantity currently held for `symbol` (`Decimal('0')` if flat)."""
        return self._positions.get(symbol, Decimal("0"))

    def positions(self) -> dict[str, Decimal]:
        """Copy of all current signed positions keyed by instrument."""
        return dict(self._positions)

    def bars(self, symbol: str, n: int | None = None) -> tuple[Bar, ...]:
        """Chronological bar history for `symbol`, optionally last `n` bars."""
        seq = self._bars.get(symbol, ())
        if n is None:
            return seq
        if n <= 0:
            raise ValueError(f"n must be positive, got {n}")
        return seq[-n:]

    def last(self, symbol: str) -> Decimal | None:
        """Latest mark price, tick LTP, or bar close for `symbol`."""
        if symbol in self._marks:
            return self._marks[symbol]
        tick = self._ticks.get(symbol)
        if tick is not None:
            return tick.ltp
        seq = self._bars.get(symbol)
        if seq:
            return seq[-1].close
        return None

    def sma(self, symbol: str, n: int) -> Decimal | None:
        """Simple moving average of the last `n` closing prices for `symbol`."""
        _require_positive_period("sma", n)
        seq = self._bars.get(symbol, ())
        if len(seq) < n:
            return None
        window = seq[-n:]
        total = sum((bar.close for bar in window), Decimal("0"))
        return total / Decimal(n)

    def ema(self, symbol: str, n: int) -> Decimal | None:
        """Exponential moving average of closing prices seeded by the first `n` SMA."""
        _require_positive_period("ema", n)
        seq = self._bars.get(symbol, ())
        if len(seq) < n:
            return None
        seed = sum((bar.close for bar in seq[:n]), Decimal("0")) / Decimal(n)
        alpha = Decimal(2) / Decimal(n + 1)
        one_minus_alpha = Decimal(1) - alpha
        value = seed
        for bar in seq[n:]:
            value = alpha * bar.close + one_minus_alpha * value
        return value

    def highest(self, symbol: str, n: int) -> Decimal | None:
        """Highest bar `high` over the last `n` bars for `symbol`."""
        _require_positive_period("highest", n)
        seq = self._bars.get(symbol, ())
        if len(seq) < n:
            return None
        return max(bar.high for bar in seq[-n:])

    def lowest(self, symbol: str, n: int) -> Decimal | None:
        """Lowest bar `low` over the last `n` bars for `symbol`."""
        _require_positive_period("lowest", n)
        seq = self._bars.get(symbol, ())
        if len(seq) < n:
            return None
        return min(bar.low for bar in seq[-n:])

    def pct_change(self, symbol: str, n: int = 1) -> Decimal | None:
        """Fractional close-to-close change over `n` bars: `(c_t - c_{t-n}) / c_{t-n}`."""
        _require_positive_period("pct_change", n)
        seq = self._bars.get(symbol, ())
        if len(seq) < n + 1:
            return None
        prev = seq[-1 - n].close
        if prev == 0:
            return None
        return (seq[-1].close - prev) / prev

    def atr(self, symbol: str, n: int) -> Decimal | None:
        """Wilder Average True Range over `n` periods (requires at least `n + 1` bars)."""
        _require_positive_period("atr", n)
        seq = self._bars.get(symbol, ())
        if len(seq) < n + 1:
            return None
        true_ranges: list[Decimal] = []
        for idx in range(1, len(seq)):
            cur = seq[idx]
            prev_close = seq[idx - 1].close
            tr = max(
                cur.high - cur.low,
                abs(cur.high - prev_close),
                abs(cur.low - prev_close),
            )
            true_ranges.append(tr)
        # Seed with arithmetic mean of first n true ranges, then Wilder smooth.
        value = sum(true_ranges[:n], Decimal("0")) / Decimal(n)
        n_dec = Decimal(n)
        n_minus_1 = Decimal(n - 1)
        for tr in true_ranges[n:]:
            value = (value * n_minus_1 + tr) / n_dec
        return value


def _require_positive_period(name: str, n: int) -> None:
    if isinstance(n, bool) or not isinstance(n, int) or n <= 0:
        raise ValueError(f"{name} period n must be a positive int, got {n!r}")


class Strategy:
    """Base class for user strategies communicating over `gm-strategy/1`.

    Subclasses declare `universe` and `every`, and implement `decide(self, view)`
    producing `self.target(...)` or `self.hold(...)`.
    """

    universe: Sequence[str] = ()
    every: str = "5m"
    warmup_bars: int = 0
    product: str = "delivery"
    name: str | None = None
    max_history_bars: int = 10000

    def __init__(self) -> None:
        self.mode: str = ""
        self.account_id: str = ""
        self.strategy_id: str = ""
        self.clock_tz: str = "Asia/Kolkata"

    def on_hello(
        self,
        *,
        mode: str,
        account_id: str,
        strategy_id: str,
        clock_tz: str,
    ) -> None:
        """Hook invoked upon receiving the engine `hello` handshake."""
        self.mode = mode
        self.account_id = account_id
        self.strategy_id = strategy_id
        self.clock_tz = clock_tz

    def on_bar(self, bar: Bar) -> None:
        """Optional hook invoked for each incoming OHLCV bar."""

    def on_tick(self, tick: Tick) -> None:
        """Optional hook invoked for each incoming quote/tick update."""

    def is_due(self, ts: str, view: View) -> bool:
        """Schedule hook invoked when the engine sends a `due` query."""
        return True

    def decide(self, view: View) -> Decision:
        """Compute desired target positions or hold from the current `View`."""
        raise NotImplementedError("Strategy subclasses must implement decide(self, view)")

    def target(
        self,
        targets: Mapping[str, DecimalLike],
        *,
        product: str | None = None,
        reason: str = "",
    ) -> Target:
        """Construct a validated `Target` decision for instruments in `self.universe`."""
        allowed = set(self.universe)
        for symbol in targets:
            if symbol not in allowed:
                raise ValueError(
                    f"instrument {symbol!r} is not in declared universe {sorted(allowed)}"
                )
        resolved_product = self.product if product is None else product
        return Target(
            targets={sym: to_decimal(qty, field=f"targets[{sym!r}]") for sym, qty in targets.items()},
            product=resolved_product,
            reason=reason,
        )

    def hold(self, reason: str = "") -> Hold:
        """Construct an explicit `Hold` decision (no position change)."""
        return Hold(reason=reason)


def _write_json_line(out: TextIO, payload: Mapping[str, Any]) -> None:
    line = json.dumps(payload, separators=(",", ":"), ensure_ascii=True)
    out.write(line + "\n")
    out.flush()


def _parse_bar(ts: str, raw: Mapping[str, Any]) -> Bar:
    return Bar(
        instrument=str(raw["instrument"]),
        interval=str(raw.get("interval", "")),
        ts=ts,
        open=parse_wire_decimal(raw["open"], field="bar.open"),
        high=parse_wire_decimal(raw["high"], field="bar.high"),
        low=parse_wire_decimal(raw["low"], field="bar.low"),
        close=parse_wire_decimal(raw["close"], field="bar.close"),
        volume=parse_wire_decimal(raw.get("volume", "0"), field="bar.volume"),
    )


def _parse_tick(ts: str, raw: Mapping[str, Any]) -> Tick:
    bid = parse_wire_decimal(raw["bid"], field="tick.bid") if raw.get("bid") is not None else None
    ask = parse_wire_decimal(raw["ask"], field="tick.ask") if raw.get("ask") is not None else None
    vol = parse_wire_decimal(raw["volume"], field="tick.volume") if raw.get("volume") is not None else None
    return Tick(
        instrument=str(raw["instrument"]),
        ts=ts,
        ltp=parse_wire_decimal(raw["ltp"], field="tick.ltp"),
        bid=bid,
        ask=ask,
        volume=vol,
    )


def _parse_decimal_map(raw: Mapping[str, Any], field: str) -> dict[str, Decimal]:
    if not isinstance(raw, Mapping):
        raise ValueError(f"{field} must be a JSON object")
    out: dict[str, Decimal] = {}
    for key, val in raw.items():
        if not isinstance(key, str):
            raise ValueError(f"{field} keys must be strings")
        out[key] = parse_wire_decimal(val, field=f"{field}[{key!r}]")
    return out


def _build_error_envelope(req_id: int, code: str, message: str) -> dict[str, Any]:
    return {
        "v": PROTOCOL_VERSION,
        "type": "error",
        "id": req_id,
        "code": code,
        "message": message,
    }


def _exc_to_error_code(exc: BaseException) -> str:
    if isinstance(exc, ZeroDivisionError):
        return "indicator_nan"
    if isinstance(exc, ValueError):
        return "invalid_decision"
    return "strategy_exception"


def run(
    strategy_cls: Union[Type[Strategy], Strategy],
    *,
    stdin: TextIO | None = None,
    stdout: TextIO | None = None,
    stderr: TextIO | None = None,
) -> int:
    """Run a `Strategy` over ADR 004 `gm-strategy/1` JSON lines on stdin/stdout.

    Accepts either a `Strategy` subclass or an already instantiated `Strategy`.
    Produces exit code `0` on graceful `shutdown` or EOF, and `1` on protocol
    version mismatch or fatal framing error.
    """
    in_stream = sys.stdin if stdin is None else stdin
    out_stream = sys.stdout if stdout is None else stdout
    err_stream = sys.stderr if stderr is None else stderr

    strategy = strategy_cls() if isinstance(strategy_cls, type) else strategy_cls
    if not isinstance(strategy, Strategy):
        raise TypeError("strategy_cls must be a Strategy subclass or instance")

    universe = list(strategy.universe)
    if not universe or not all(isinstance(sym, str) and sym for sym in universe):
        raise ValueError("Strategy.universe must be a non-empty sequence of instrument strings")
    universe_set = set(universe)

    max_hist = strategy.max_history_bars
    if max_hist <= 0:
        raise ValueError("Strategy.max_history_bars must be positive")

    bars_by_symbol: dict[str, deque[Bar]] = {sym: deque(maxlen=max_hist) for sym in universe}
    ticks_by_symbol: dict[str, Tick] = {}

    last_positions: dict[str, Decimal] = {}
    last_marks: dict[str, Decimal] = {}
    last_equity = Decimal("0")
    last_cash = Decimal("0")
    last_allocation = Decimal("0")
    last_open_orders = 0

    for raw_line in in_stream:
        if len(raw_line.encode("utf-8")) > MAX_LINE_BYTES:
            err_stream.write("gm-strategy/1: incoming message exceeds 4 MiB limit\n")
            err_stream.flush()
            return 1
        line = raw_line.strip()
        if not line:
            continue
        try:
            msg = json.loads(line)
        except json.JSONDecodeError as exc:
            err_stream.write(f"gm-strategy/1: malformed JSON: {exc}\n")
            err_stream.flush()
            return 1

        if not isinstance(msg, dict):
            err_stream.write("gm-strategy/1: message must be a JSON object\n")
            err_stream.flush()
            return 1

        version = msg.get("v")
        if version != PROTOCOL_VERSION:
            err_stream.write(
                f"gm-strategy/1: unsupported protocol version {version!r}\n"
            )
            err_stream.flush()
            return 1

        msg_type = msg.get("type")

        if msg_type == "hello":
            req_id = msg.get("id")
            if not isinstance(req_id, int) or isinstance(req_id, bool):
                err_stream.write("gm-strategy/1: hello missing integer id\n")
                err_stream.flush()
                return 1
            strategy.on_hello(
                mode=str(msg.get("mode", "")),
                account_id=str(msg.get("account_id", "")),
                strategy_id=str(msg.get("strategy_id", "")),
                clock_tz=str(msg.get("clock_tz", "Asia/Kolkata")),
            )
            ack = {
                "v": PROTOCOL_VERSION,
                "type": "hello_ack",
                "id": req_id,
                "name": strategy.name or type(strategy).__name__,
                "universe": universe,
                "cadence": strategy.every,
                "warmup_bars": int(strategy.warmup_bars),
            }
            _write_json_line(out_stream, ack)

        elif msg_type == "market":
            ts = str(msg.get("ts", ""))
            if "bar" in msg and msg["bar"] is not None:
                bar = _parse_bar(ts, msg["bar"])
                if bar.instrument not in bars_by_symbol:
                    bars_by_symbol[bar.instrument] = deque(maxlen=max_hist)
                bars_by_symbol[bar.instrument].append(bar)
                last_marks[bar.instrument] = bar.close
                strategy.on_bar(bar)
            elif "tick" in msg and msg["tick"] is not None:
                tick = _parse_tick(ts, msg["tick"])
                ticks_by_symbol[tick.instrument] = tick
                last_marks[tick.instrument] = tick.ltp
                strategy.on_tick(tick)

        elif msg_type == "due":
            req_id = msg.get("id")
            if not isinstance(req_id, int) or isinstance(req_id, bool):
                err_stream.write("gm-strategy/1: due missing integer id\n")
                err_stream.flush()
                return 1
            ts = str(msg.get("ts", ""))
            view = View(
                ts=ts,
                positions=last_positions,
                marks=last_marks,
                equity=last_equity,
                cash=last_cash,
                allocation=last_allocation,
                open_orders=last_open_orders,
                bars_by_symbol=bars_by_symbol,
                ticks_by_symbol=ticks_by_symbol,
            )
            try:
                due_flag = bool(strategy.is_due(ts, view))
            except Exception as exc:  # noqa: BLE001 - reported over protocol
                _write_json_line(
                    out_stream,
                    _build_error_envelope(req_id, _exc_to_error_code(exc), str(exc)),
                )
            else:
                _write_json_line(
                    out_stream,
                    {
                        "v": PROTOCOL_VERSION,
                        "type": "due_ack",
                        "id": req_id,
                        "due": due_flag,
                    },
                )

        elif msg_type == "decide":
            req_id = msg.get("id")
            if not isinstance(req_id, int) or isinstance(req_id, bool):
                err_stream.write("gm-strategy/1: decide missing integer id\n")
                err_stream.flush()
                return 1
            ts = str(msg.get("ts", ""))
            raw_view = msg.get("view")
            if not isinstance(raw_view, dict):
                _write_json_line(
                    out_stream,
                    _build_error_envelope(req_id, "invalid_view", "decide missing view object"),
                )
                continue
            try:
                last_positions = _parse_decimal_map(raw_view.get("positions", {}), "view.positions")
                last_marks = _parse_decimal_map(raw_view.get("marks", {}), "view.marks")
                last_equity = parse_wire_decimal(raw_view.get("equity", "0"), field="view.equity")
                last_cash = parse_wire_decimal(raw_view.get("cash", "0"), field="view.cash")
                last_allocation = parse_wire_decimal(
                    raw_view.get("allocation", "0"), field="view.allocation"
                )
                raw_open = raw_view.get("open_orders", 0)
                if isinstance(raw_open, bool) or not isinstance(raw_open, int):
                    raise ValueError("view.open_orders must be an integer")
                last_open_orders = raw_open

                view = View(
                    ts=ts,
                    positions=last_positions,
                    marks=last_marks,
                    equity=last_equity,
                    cash=last_cash,
                    allocation=last_allocation,
                    open_orders=last_open_orders,
                    bars_by_symbol=bars_by_symbol,
                    ticks_by_symbol=ticks_by_symbol,
                )
                decision = strategy.decide(view)
                if isinstance(decision, Hold):
                    wire = decision.to_wire(req_id)
                elif isinstance(decision, Target):
                    for sym in decision.targets:
                        if sym not in universe_set:
                            raise ValueError(
                                f"target instrument {sym!r} is outside declared universe"
                            )
                    wire = decision.to_wire(req_id)
                else:
                    raise TypeError(
                        f"decide must produce Target or Hold, got {type(decision).__name__}"
                    )
            except Exception as exc:  # noqa: BLE001 - reported over protocol
                _write_json_line(
                    out_stream,
                    _build_error_envelope(req_id, _exc_to_error_code(exc), str(exc)),
                )
            else:
                _write_json_line(out_stream, wire)

        elif msg_type == "shutdown":
            return 0

        else:
            req_id = msg.get("id")
            if isinstance(req_id, int) and not isinstance(req_id, bool):
                _write_json_line(
                    out_stream,
                    _build_error_envelope(
                        req_id, "unknown_message_type", f"unsupported type: {msg_type!r}"
                    ),
                )
            else:
                err_stream.write(f"gm-strategy/1: ignoring unknown message type {msg_type!r}\n")
                err_stream.flush()

    return 0
