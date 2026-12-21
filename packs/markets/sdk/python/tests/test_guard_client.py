"""Unit tests for the pure-stdlib `GuardClient` (offline, zero sockets)."""

from __future__ import annotations

from decimal import Decimal
from email.message import Message
import io
import json
from pathlib import Path
import sys
import unittest
from unittest import mock
from urllib.error import HTTPError
from urllib.parse import parse_qs, urlparse
from urllib.request import Request

_SDK_ROOT = str(Path(__file__).resolve().parent.parent)
if _SDK_ROOT not in sys.path:
    sys.path.insert(0, _SDK_ROOT)

from geometer_markets import (
    GuardClient,
    GuardError,
    IdempotencyConflictError,
    OutcomeUnknownError,
    RateLimitError,
    RefusedError,
    UnauthorizedError,
)


class _FakeResponse:
    def __init__(self, payload: dict) -> None:
        self._raw = json.dumps(payload).encode("utf-8")

    def read(self) -> bytes:
        return self._raw

    def __enter__(self) -> _FakeResponse:
        return self

    def __exit__(self, *args: object) -> None:
        return None


def _http_error(
    url: str,
    status: int,
    body: dict,
    headers: dict[str, str] | None = None,
) -> HTTPError:
    msg = Message()
    msg["Content-Type"] = "application/json"
    if headers:
        for k, v in headers.items():
            msg[k] = v
    fp = io.BytesIO(json.dumps(body).encode("utf-8"))
    return HTTPError(url, status, f"HTTP {status}", msg, fp)


class _FakeGuardTransport:
    """In-process ADR 002 Order Guard simulator for deterministic offline tests."""

    valid_key = "gm_paper_0123abcd_testsecretkeyvalue"

    def __init__(self) -> None:
        self.recorded_requests: list[dict] = []

    def open(self, req: Request, timeout: float = 10.0) -> _FakeResponse:
        parsed = urlparse(req.full_url)
        method = req.get_method()
        auth_header = req.get_header("Authorization")
        body = json.loads(req.data.decode("utf-8")) if req.data else None
        query = parse_qs(parsed.query)
        self.recorded_requests.append(
            {
                "method": method,
                "path": parsed.path,
                "query": query,
                "body": body,
                "auth": auth_header,
                "timeout": timeout,
            }
        )

        if method == "GET" and parsed.path == "/healthz":
            return _FakeResponse({"status": "ok"})

        if auth_header != f"Bearer {self.valid_key}":
            raise _http_error(
                req.full_url,
                401,
                {
                    "refused": {
                        "code": "unauthorized",
                        "message": "Invalid or missing local key.",
                        "limit": "auth",
                        "decision_id": "evt_00000000000000000000000000000001",
                    }
                },
            )

        if method == "POST" and parsed.path == "/v1/orders":
            assert body is not None
            cid = body["client_order_id"]
            if cid == "refuse_notional":
                raise _http_error(
                    req.full_url,
                    422,
                    {
                        "refused": {
                            "code": "order_notional_cap",
                            "message": "Order value 250000 INR exceeds per-order limit 100000 INR.",
                            "limit": "order_notional_cap",
                            "decision_id": "dec_019b8c7d6e5f4a3b2c1d0e9f8a7b6c5d",
                        }
                    },
                )
            if cid == "refuse_rate":
                raise _http_error(
                    req.full_url,
                    429,
                    {
                        "refused": {
                            "code": "order_rate",
                            "message": "Exchange OPS limit reached.",
                            "limit": "ops_rate",
                            "decision_id": "dec_00000000000000000000000000000002",
                        }
                    },
                    headers={"Retry-After": "1"},
                )
            if cid == "refuse_conflict":
                raise _http_error(
                    req.full_url,
                    409,
                    {
                        "refused": {
                            "code": "idempotency_conflict",
                            "message": "client_order_id reused with different parameters.",
                            "limit": "idempotency",
                            "decision_id": "evt_00000000000000000000000000000003",
                        }
                    },
                )
            if cid == "refuse_unknown":
                raise _http_error(
                    req.full_url,
                    409,
                    {
                        "refused": {
                            "code": "outcome_unknown",
                            "message": "Pending unknown broker outcome blocks new openings.",
                            "limit": "unknown_outcome",
                            "decision_id": "dec_00000000000000000000000000000004",
                        }
                    },
                )
            return _FakeResponse({"order_id": "ord_123", "status": "accepted", "echo": body})

        if method == "PUT" and parsed.path == "/v1/orders/ord_123":
            return _FakeResponse({"order_id": "ord_123", "status": "modified", "echo": body})

        if method == "DELETE" and parsed.path == "/v1/orders/ord_123":
            return _FakeResponse({"order_id": "ord_123", "status": "cancelled"})

        if method == "GET" and parsed.path == "/v1/orders/ord_123":
            return _FakeResponse({"order_id": "ord_123", "status": "open"})

        if method == "GET" and parsed.path == "/v1/orders":
            return _FakeResponse({"orders": [], "query": query})

        if method == "GET" and parsed.path in (
            "/v1/positions",
            "/v1/holdings",
            "/v1/funds",
            "/v1/limits",
            "/v1/stop",
            "/v1/record/head",
        ):
            return _FakeResponse({"route": parsed.path, "query": query})

        if method == "POST" and parsed.path == "/v1/charges/preview":
            return _FakeResponse({"total": "24.85", "rate_card": "nse-2026-04-01", "echo": body})

        if method == "POST" and parsed.path == "/v1/stop":
            return _FakeResponse({"status": "engaged", "echo": body})

        raise _http_error(req.full_url, 404, {"error": "not found"})


class TestGuardClient(unittest.TestCase):
    def setUp(self) -> None:
        self.transport = _FakeGuardTransport()
        self.base_url = "http://127.0.0.1:7878"
        self.client = GuardClient(
            base_url=self.base_url,
            api_key=_FakeGuardTransport.valid_key,
        )

    def test_loopback_enforcement_and_secret_redaction(self) -> None:
        with self.assertRaises(ValueError):
            GuardClient("http://192.168.1.50:7878", api_key="gm_paper_12345678_secret")
        with self.assertRaises(ValueError):
            GuardClient("http://example.com:7878", api_key="gm_paper_12345678_secret")
        remote = GuardClient(
            "https://tunnel.internal:7878",
            api_key="gm_paper_12345678_secret",
            allow_non_loopback=True,
        )
        self.assertEqual(remote.base_url, "https://tunnel.internal:7878")
        self.assertNotIn("secret", repr(remote))

    def test_all_v1_endpoints_and_decimal_encoding(self) -> None:
        with mock.patch("geometer_markets.guard.urlopen", side_effect=self.transport.open):
            self.assertEqual(self.client.healthz(), {"status": "ok"})

            placed = self.client.place_order(
                client_order_id="cid_00000001",
                account_id="paper-1",
                strategy_id="crossover",
                instrument="NSE:NIFTYBEES",
                side="buy",
                order_type="limit",
                product="delivery",
                quantity=100,
                price=Decimal("271.50"),
                reason="sma crossover",
            )
            self.assertEqual(placed["order_id"], "ord_123")
            self.assertEqual(placed["echo"]["quantity"], "100")
            self.assertEqual(placed["echo"]["price"], "271.5")

            modified = self.client.modify_order(
                "ord_123",
                client_modify_id="mod_00000001",
                price=Decimal("272.00"),
            )
            self.assertEqual(modified["echo"]["price"], "272")

            self.assertEqual(self.client.order("ord_123")["status"], "open")
            self.assertEqual(self.client.cancel_order("ord_123")["status"], "cancelled")

            listed = self.client.orders(
                account_id="paper-1",
                strategy_id="crossover",
                outside_only=False,
            )
            self.assertEqual(listed["query"]["outside_only"], ["false"])

            self.assertEqual(self.client.positions(account_id="paper-1")["route"], "/v1/positions")
            self.assertEqual(self.client.holdings(account_id="paper-1")["route"], "/v1/holdings")
            self.assertEqual(self.client.funds(account_id="paper-1")["route"], "/v1/funds")
            self.assertEqual(self.client.limits(account_id="paper-1")["route"], "/v1/limits")
            self.assertEqual(self.client.stop_status(account_id="paper-1")["route"], "/v1/stop")
            self.assertEqual(
                self.client.record_head(account_id="paper-1")["route"], "/v1/record/head"
            )

            preview = self.client.preview_charges(
                account_id="paper-1",
                strategy_id="crossover",
                instrument="NSE:NIFTYBEES",
                side="buy",
                order_type="limit",
                product="delivery",
                quantity=100,
                price="271.50",
            )
            self.assertEqual(preview["total"], "24.85")
            self.assertEqual(preview["echo"]["price"], "271.5")

            stop = self.client.engage_stop(
                scope="strategy",
                mode="no_new_risk",
                account_id="paper-1",
                target="crossover",
                reason="manual halt",
            )
            self.assertEqual(stop["status"], "engaged")

    def test_typed_refusal_exceptions(self) -> None:
        with mock.patch("geometer_markets.guard.urlopen", side_effect=self.transport.open):
            bad_auth = GuardClient(base_url=self.base_url, api_key="gm_paper_00000000_wrong")
            with self.assertRaises(UnauthorizedError) as ctx_auth:
                bad_auth.limits()
            self.assertEqual(ctx_auth.exception.status_code, 401)
            self.assertEqual(ctx_auth.exception.code, "unauthorized")

            with self.assertRaises(RefusedError) as ctx_ref:
                self.client.place_order(
                    client_order_id="refuse_notional",
                    account_id="paper-1",
                    strategy_id="crossover",
                    instrument="NSE:NIFTYBEES",
                    side="buy",
                    order_type="limit",
                    product="delivery",
                    quantity=1000,
                    price="250",
                )
            self.assertEqual(ctx_ref.exception.code, "order_notional_cap")
            self.assertEqual(ctx_ref.exception.limit, "order_notional_cap")
            self.assertEqual(
                ctx_ref.exception.decision_id, "dec_019b8c7d6e5f4a3b2c1d0e9f8a7b6c5d"
            )
            self.assertEqual(ctx_ref.exception.status_code, 422)

            with self.assertRaises(RateLimitError) as ctx_rate:
                self.client.place_order(
                    client_order_id="refuse_rate",
                    account_id="paper-1",
                    strategy_id="crossover",
                    instrument="NSE:NIFTYBEES",
                    side="buy",
                    order_type="limit",
                    product="delivery",
                    quantity=1,
                    price="250",
                )
            self.assertEqual(ctx_rate.exception.status_code, 429)
            self.assertEqual(ctx_rate.exception.retry_after, 1.0)

            with self.assertRaises(IdempotencyConflictError) as ctx_conf:
                self.client.place_order(
                    client_order_id="refuse_conflict",
                    account_id="paper-1",
                    strategy_id="crossover",
                    instrument="NSE:NIFTYBEES",
                    side="buy",
                    order_type="limit",
                    product="delivery",
                    quantity=1,
                    price="250",
                )
            self.assertEqual(ctx_conf.exception.status_code, 409)

            with self.assertRaises(OutcomeUnknownError) as ctx_unk:
                self.client.place_order(
                    client_order_id="refuse_unknown",
                    account_id="paper-1",
                    strategy_id="crossover",
                    instrument="NSE:NIFTYBEES",
                    side="buy",
                    order_type="limit",
                    product="delivery",
                    quantity=1,
                    price="250",
                )
            self.assertEqual(ctx_unk.exception.code, "outcome_unknown")

    def test_validation_guards(self) -> None:
        with self.assertRaises(ValueError):
            self.client.cancel_order("../admin")
        with self.assertRaises(ValueError):
            self.client.engage_stop(scope="strategy", mode="close_positions")
        with self.assertRaises(ValueError):
            self.client.place_order(
                client_order_id="cid_no_price",
                account_id="paper-1",
                strategy_id="crossover",
                instrument="NSE:NIFTYBEES",
                side="buy",
                order_type="limit",
                product="delivery",
                quantity=10,
            )
        with mock.patch("geometer_markets.guard.urlopen", side_effect=self.transport.open):
            with self.assertRaises(GuardError):
                self.client._request("GET", "/v1/does-not-exist")


if __name__ == "__main__":
    unittest.main()
