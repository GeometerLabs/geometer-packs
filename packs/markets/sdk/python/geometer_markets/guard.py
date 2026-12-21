"""Pure-stdlib HTTP client for the local Geometer Order Guard (`/v1/*`).

Purpose: provide a zero-dependency Python client implementing ADR 002's
`/v1/*` API, exact base-10 decimal encoding, loopback-only URL safety, and
typed exception mapping for structured guard refusals.
"""

from __future__ import annotations

import ipaddress
import json
import re
from typing import Any, Mapping
from urllib.error import HTTPError, URLError
from urllib.parse import urlencode, urlparse
from urllib.request import Request, urlopen

from .decimal_util import DecimalLike, format_decimal

DEFAULT_GUARD_URL = "http://127.0.0.1:7878"

_SAFE_PATH_ID_RE = re.compile(r"^[A-Za-z0-9_-]{1,64}$")
_VALID_SIDES = frozenset({"buy", "sell"})
_VALID_ORDER_TYPES = frozenset({"limit", "market_protected", "sl_limit"})
_VALID_PRODUCTS = frozenset({"intraday", "delivery", "carry"})
_VALID_VALIDITIES = frozenset({"DAY", "IOC"})
_VALID_STOP_SCOPES = frozenset({"strategy", "account", "global"})
_VALID_STOP_MODES = frozenset({"no_new_risk", "cancel_all"})


class GuardError(Exception):
    """Base exception raised for any Order Guard API or transport failure."""

    def __init__(
        self,
        message: str,
        *,
        status_code: int | None = None,
        code: str | None = None,
        limit: str | None = None,
        decision_id: str | None = None,
        raw_body: Any = None,
    ) -> None:
        super().__init__(message)
        self.message = message
        self.status_code = status_code
        self.code = code
        self.limit = limit
        self.decision_id = decision_id
        self.raw_body = raw_body


class RefusedError(GuardError):
    """Structured refusal emitted by the Order Guard (`{"refused": {...}}`)."""

    def __init__(
        self,
        code: str,
        message: str,
        limit: str,
        decision_id: str,
        status_code: int,
        *,
        raw_body: Any = None,
    ) -> None:
        super().__init__(
            f"[{code}] {message} (limit={limit}, decision_id={decision_id})",
            status_code=status_code,
            code=code,
            limit=limit,
            decision_id=decision_id,
            raw_body=raw_body,
        )
        self.code = code
        self.message = message
        self.limit = limit
        self.decision_id = decision_id
        self.status_code = status_code


class UnauthorizedError(RefusedError):
    """Raised on HTTP 401 when the local guard key is missing, invalid, or revoked."""


class IdempotencyConflictError(RefusedError):
    """Raised on HTTP 409 for `idempotency_conflict` or `order_in_flight`."""


class RateLimitError(RefusedError):
    """Raised on HTTP 429 when the exchange OPS threshold wait queue expires."""

    def __init__(
        self,
        code: str,
        message: str,
        limit: str,
        decision_id: str,
        status_code: int,
        *,
        retry_after: float | None = None,
        raw_body: Any = None,
    ) -> None:
        super().__init__(
            code=code,
            message=message,
            limit=limit,
            decision_id=decision_id,
            status_code=status_code,
            raw_body=raw_body,
        )
        self.retry_after = retry_after


class OutcomeUnknownError(RefusedError):
    """Raised when an order's fate at the broker is unknown (`outcome_unknown`)."""


def _validate_base_url(base_url: str, *, allow_non_loopback: bool) -> str:
    parsed = urlparse(base_url)
    if parsed.scheme not in ("http", "https"):
        raise ValueError(f"base_url scheme must be http or https, got {parsed.scheme!r}")
    if parsed.username or parsed.password:
        raise ValueError("base_url must not contain embedded credentials")
    if parsed.query or parsed.fragment:
        raise ValueError("base_url must not contain query parameters or fragments")
    host = parsed.hostname
    if not host:
        raise ValueError(f"base_url missing host: {base_url!r}")

    if not allow_non_loopback:
        if parsed.scheme != "http":
            raise ValueError(
                "local loopback guard uses plain http://127.0.0.1; pass allow_non_loopback=True for remote tunnels"
            )
        if not _is_loopback_host(host):
            raise ValueError(
                f"refusing non-loopback guard host {host!r}; use an SSH/IAP tunnel or pass allow_non_loopback=True explicitly"
            )

    return base_url.rstrip("/")


def _is_loopback_host(host: str) -> bool:
    if host.lower() == "localhost":
        return True
    try:
        return ipaddress.ip_address(host).is_loopback
    except ValueError:
        return False


def _validate_path_id(value: str, *, name: str) -> str:
    if not isinstance(value, str) or not _SAFE_PATH_ID_RE.match(value):
        raise ValueError(f"{name} must match {_SAFE_PATH_ID_RE.pattern}, got {value!r}")
    return value


def _parse_retry_after(header_val: str | None) -> float | None:
    if not header_val:
        return None
    try:
        return float(header_val.strip())
    except ValueError:
        return None


def _raise_for_http_error(exc: HTTPError) -> None:
    status = exc.code
    retry_after = _parse_retry_after(exc.headers.get("Retry-After") if exc.headers else None)
    try:
        raw_bytes = exc.read() if exc.fp is not None else b""
    finally:
        exc.close()
    text = raw_bytes.decode("utf-8", errors="replace")

    parsed: Any = None
    try:
        parsed = json.loads(text) if text else None
    except json.JSONDecodeError:
        parsed = None

    if isinstance(parsed, dict) and isinstance(parsed.get("refused"), dict):
        ref = parsed["refused"]
        code = str(ref.get("code", "unknown_refusal"))
        message = str(ref.get("message", text or f"HTTP {status}"))
        limit = str(ref.get("limit", ""))
        decision_id = str(ref.get("decision_id", ""))

        if status == 401 or code == "unauthorized":
            raise UnauthorizedError(code, message, limit, decision_id, status, raw_body=parsed) from exc
        if code == "outcome_unknown":
            raise OutcomeUnknownError(code, message, limit, decision_id, status, raw_body=parsed) from exc
        if status == 409 and code in ("idempotency_conflict", "order_in_flight"):
            raise IdempotencyConflictError(code, message, limit, decision_id, status, raw_body=parsed) from exc
        if status == 429 or code == "order_rate":
            raise RateLimitError(
                code,
                message,
                limit,
                decision_id,
                status,
                retry_after=retry_after,
                raw_body=parsed,
            ) from exc
        raise RefusedError(code, message, limit, decision_id, status, raw_body=parsed) from exc

    if status == 401:
        raise UnauthorizedError(
            "unauthorized",
            text or "Unauthorized",
            "auth",
            "",
            status,
            raw_body=parsed if parsed is not None else text,
        ) from exc

    if status == 429:
        raise RateLimitError(
            "order_rate",
            text or "Rate limit exceeded",
            "ops_rate",
            "",
            status,
            retry_after=retry_after,
            raw_body=parsed if parsed is not None else text,
        ) from exc

    raise GuardError(
        f"Order Guard HTTP {status}: {text or exc.reason}",
        status_code=status,
        raw_body=parsed if parsed is not None else text,
    ) from exc


class GuardClient:
    """Client for the local Geometer Markets Order Guard `/v1/*` HTTP API.

    Uses only the Python standard library (`urllib.request`) and restricts
    requests to loopback addresses unless `allow_non_loopback=True` is passed.
    """

    def __init__(
        self,
        base_url: str = DEFAULT_GUARD_URL,
        *,
        api_key: str,
        timeout: float = 10.0,
        allow_non_loopback: bool = False,
    ) -> None:
        if not isinstance(api_key, str) or not api_key.strip():
            raise ValueError("api_key must be a non-empty local guard key")
        if timeout <= 0:
            raise ValueError("timeout must be positive")
        self._base_url = _validate_base_url(base_url, allow_non_loopback=allow_non_loopback)
        self._api_key = api_key
        self._timeout = float(timeout)

    def __repr__(self) -> str:
        # Never expose api_key in repr or logs (ADR 002 Section 2.2).
        return f"GuardClient(base_url={self._base_url!r}, timeout={self._timeout!r})"

    @property
    def base_url(self) -> str:
        """Configured Order Guard base URL."""
        return self._base_url

    def _request(
        self,
        method: str,
        path: str,
        *,
        query: Mapping[str, str] | None = None,
        body: Mapping[str, Any] | None = None,
        auth: bool = True,
    ) -> Any:
        url = f"{self._base_url}{path}"
        if query:
            filtered = {k: v for k, v in query.items() if v is not None}
            if filtered:
                url = f"{url}?{urlencode(filtered)}"

        headers: dict[str, str] = {"Accept": "application/json"}
        if auth:
            headers["Authorization"] = f"Bearer {self._api_key}"

        data: bytes | None = None
        if body is not None:
            headers["Content-Type"] = "application/json; charset=utf-8"
            data = json.dumps(body, separators=(",", ":"), ensure_ascii=True).encode("utf-8")

        req = Request(url=url, data=data, headers=headers, method=method)
        try:
            with urlopen(req, timeout=self._timeout) as resp:
                raw = resp.read().decode("utf-8")
                return json.loads(raw) if raw else {}
        except HTTPError as exc:
            _raise_for_http_error(exc)
        except URLError as exc:
            raise GuardError(f"Order Guard connection error: {exc.reason}") from exc
        except TimeoutError as exc:
            raise GuardError("Order Guard request timed out") from exc

    def healthz(self) -> dict[str, Any]:
        """Query `GET /healthz` without authentication."""
        return self._request("GET", "/healthz", auth=False)

    def place_order(
        self,
        *,
        client_order_id: str,
        account_id: str,
        strategy_id: str,
        instrument: str,
        side: str,
        order_type: str,
        product: str,
        quantity: DecimalLike,
        price: DecimalLike | None = None,
        trigger_price: DecimalLike | None = None,
        validity: str = "DAY",
        reduce_only: bool = False,
        reason: str | None = None,
    ) -> dict[str, Any]:
        """Submit a bounded order via `POST /v1/orders`."""
        side_norm = side.lower()
        if side_norm not in _VALID_SIDES:
            raise ValueError(f"side must be one of {sorted(_VALID_SIDES)}, got {side!r}")
        order_type_norm = order_type.lower()
        if order_type_norm not in _VALID_ORDER_TYPES:
            raise ValueError(
                f"order_type must be one of {sorted(_VALID_ORDER_TYPES)}, got {order_type!r}"
            )
        product_norm = product.lower()
        if product_norm not in _VALID_PRODUCTS:
            raise ValueError(
                f"product must be one of {sorted(_VALID_PRODUCTS)}, got {product!r}"
            )
        validity_norm = validity.upper()
        if validity_norm not in _VALID_VALIDITIES:
            raise ValueError(
                f"validity must be one of {sorted(_VALID_VALIDITIES)}, got {validity!r}"
            )
        if order_type_norm in ("limit", "sl_limit") and price is None:
            raise ValueError(f"price is required for order_type {order_type_norm!r}")

        payload: dict[str, Any] = {
            "client_order_id": client_order_id,
            "account_id": account_id,
            "strategy_id": strategy_id,
            "instrument": instrument,
            "side": side_norm,
            "order_type": order_type_norm,
            "product": product_norm,
            "quantity": format_decimal(quantity, field="quantity"),
            "validity": validity_norm,
            "reduce_only": bool(reduce_only),
        }
        if price is not None:
            payload["price"] = format_decimal(price, field="price")
        if trigger_price is not None:
            payload["trigger_price"] = format_decimal(trigger_price, field="trigger_price")
        if reason is not None:
            payload["reason"] = reason
        return self._request("POST", "/v1/orders", body=payload)

    def modify_order(
        self,
        order_id: str,
        *,
        client_modify_id: str,
        quantity: DecimalLike | None = None,
        price: DecimalLike | None = None,
        trigger_price: DecimalLike | None = None,
        order_type: str | None = None,
    ) -> dict[str, Any]:
        """Modify an open guard-tracked order via `PUT /v1/orders/{id}`."""
        safe_id = _validate_path_id(order_id, name="order_id")
        payload: dict[str, Any] = {"client_modify_id": client_modify_id}
        if quantity is not None:
            payload["quantity"] = format_decimal(quantity, field="quantity")
        if price is not None:
            payload["price"] = format_decimal(price, field="price")
        if trigger_price is not None:
            payload["trigger_price"] = format_decimal(trigger_price, field="trigger_price")
        if order_type is not None:
            order_type_norm = order_type.lower()
            if order_type_norm not in _VALID_ORDER_TYPES:
                raise ValueError(
                    f"order_type must be one of {sorted(_VALID_ORDER_TYPES)}, got {order_type!r}"
                )
            payload["order_type"] = order_type_norm
        if len(payload) == 1:
            raise ValueError("modify_order requires at least one updated field")
        return self._request("PUT", f"/v1/orders/{safe_id}", body=payload)

    def cancel_order(self, order_id: str) -> dict[str, Any]:
        """Cancel an open guard-tracked order via `DELETE /v1/orders/{id}`."""
        safe_id = _validate_path_id(order_id, name="order_id")
        return self._request("DELETE", f"/v1/orders/{safe_id}")

    def order(self, order_id: str) -> dict[str, Any]:
        """Fetch a single order by guard `order_id` or `client_order_id`."""
        safe_id = _validate_path_id(order_id, name="order_id")
        return self._request("GET", f"/v1/orders/{safe_id}")

    def orders(
        self,
        *,
        account_id: str | None = None,
        strategy_id: str | None = None,
        status: str | None = None,
        outside_only: bool | None = None,
    ) -> dict[str, Any]:
        """List orders for `account_id` via `GET /v1/orders`."""
        query: dict[str, str] = {}
        if account_id is not None:
            query["account_id"] = account_id
        if strategy_id is not None:
            query["strategy_id"] = strategy_id
        if status is not None:
            query["status"] = status
        if outside_only is not None:
            query["outside_only"] = "true" if outside_only else "false"
        return self._request("GET", "/v1/orders", query=query)

    def positions(self, *, account_id: str | None = None) -> dict[str, Any]:
        """Fetch reconciled net and day positions via `GET /v1/positions`."""
        query = {"account_id": account_id} if account_id is not None else None
        return self._request("GET", "/v1/positions", query=query)

    def holdings(self, *, account_id: str | None = None) -> dict[str, Any]:
        """Fetch delivery holdings (including unsettled T+1) via `GET /v1/holdings`."""
        query = {"account_id": account_id} if account_id is not None else None
        return self._request("GET", "/v1/holdings", query=query)

    def funds(self, *, account_id: str | None = None) -> dict[str, Any]:
        """Fetch cash, margin, and reserved risk budget via `GET /v1/funds`."""
        query = {"account_id": account_id} if account_id is not None else None
        return self._request("GET", "/v1/funds", query=query)

    def preview_charges(
        self,
        *,
        account_id: str,
        strategy_id: str,
        instrument: str,
        side: str,
        order_type: str,
        product: str,
        quantity: DecimalLike,
        price: DecimalLike | None = None,
        trigger_price: DecimalLike | None = None,
        validity: str = "DAY",
        reduce_only: bool = False,
    ) -> dict[str, Any]:
        """Dry-run itemized statutory charges and risk check via `POST /v1/charges/preview`."""
        side_norm = side.lower()
        if side_norm not in _VALID_SIDES:
            raise ValueError(f"side must be one of {sorted(_VALID_SIDES)}, got {side!r}")
        order_type_norm = order_type.lower()
        if order_type_norm not in _VALID_ORDER_TYPES:
            raise ValueError(
                f"order_type must be one of {sorted(_VALID_ORDER_TYPES)}, got {order_type!r}"
            )
        product_norm = product.lower()
        if product_norm not in _VALID_PRODUCTS:
            raise ValueError(
                f"product must be one of {sorted(_VALID_PRODUCTS)}, got {product!r}"
            )
        payload: dict[str, Any] = {
            "account_id": account_id,
            "strategy_id": strategy_id,
            "instrument": instrument,
            "side": side_norm,
            "order_type": order_type_norm,
            "product": product_norm,
            "quantity": format_decimal(quantity, field="quantity"),
            "validity": validity.upper(),
            "reduce_only": bool(reduce_only),
        }
        if price is not None:
            payload["price"] = format_decimal(price, field="price")
        if trigger_price is not None:
            payload["trigger_price"] = format_decimal(trigger_price, field="trigger_price")
        return self._request("POST", "/v1/charges/preview", body=payload)

    def limits(self, *, account_id: str | None = None) -> dict[str, Any]:
        """Fetch active read-only risk limits and daily counters via `GET /v1/limits`."""
        query = {"account_id": account_id} if account_id is not None else None
        return self._request("GET", "/v1/limits", query=query)

    def stop_status(self, *, account_id: str | None = None) -> dict[str, Any]:
        """Fetch read-only stop-switch states via `GET /v1/stop`."""
        query = {"account_id": account_id} if account_id is not None else None
        return self._request("GET", "/v1/stop", query=query)

    def engage_stop(
        self,
        *,
        scope: str,
        mode: str,
        account_id: str | None = None,
        target: str | None = None,
        reason: str = "",
    ) -> dict[str, Any]:
        """Engage or tighten a stop switch (`no_new_risk` or `cancel_all`) via `POST /v1/stop`.

        Re-arming or downgrading a stop switch is strictly human-only via the
        local terminal or admin UI (ADR 002 Section 2.4).
        """
        scope_norm = scope.lower()
        if scope_norm not in _VALID_STOP_SCOPES:
            raise ValueError(
                f"scope must be one of {sorted(_VALID_STOP_SCOPES)}, got {scope!r}"
            )
        mode_norm = mode.lower()
        if mode_norm not in _VALID_STOP_MODES:
            raise ValueError(
                f"bot keys may only engage {sorted(_VALID_STOP_MODES)}, got {mode!r}"
            )
        payload: dict[str, Any] = {
            "scope": scope_norm,
            "mode": mode_norm,
        }
        if account_id is not None:
            payload["account_id"] = account_id
        if target is not None:
            payload["target"] = target
        if reason:
            payload["reason"] = reason
        return self._request("POST", "/v1/stop", body=payload)

    def record_head(self, *, account_id: str | None = None) -> dict[str, Any]:
        """Fetch the signed audit hash-chain head metadata via `GET /v1/record/head`."""
        query = {"account_id": account_id} if account_id is not None else None
        return self._request("GET", "/v1/record/head", query=query)
