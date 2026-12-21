"""Exact base-10 decimal helpers for Geometer Markets wire protocols.

Purpose: enforce ADR 002 and ADR 004 exact decimal encoding so Python and Go
exchange canonical base-10 decimal strings without IEEE 754 float drift.
"""

from __future__ import annotations

from decimal import Decimal, InvalidOperation
import re
from typing import Union

DecimalLike = Union[Decimal, int, str]

# Exact base-10 decimal grammar from ADR 002 Section 3.1.
_WIRE_DECIMAL_RE = re.compile(r"^-?(0|[1-9][0-9]*)(\.[0-9]+)?$")


def parse_wire_decimal(value: object, *, field: str = "value") -> Decimal:
    """Parse an exact canonical decimal string received over the wire.

    Rejects JSON numbers (int/float/bool), whitespace-padded strings, scientific
    notation, NaN, and Infinity to preserve cross-language determinism.
    """
    if not isinstance(value, str):
        raise ValueError(
            f"{field} must be a base-10 decimal string, got {type(value).__name__}"
        )
    if not _WIRE_DECIMAL_RE.match(value):
        raise ValueError(f"{field} is not a valid base-10 decimal string: {value!r}")
    try:
        dec = Decimal(value)
    except InvalidOperation as exc:
        raise ValueError(f"{field} could not be parsed as Decimal: {value!r}") from exc
    if not dec.is_finite():
        raise ValueError(f"{field} must be finite: {value!r}")
    return dec


def to_decimal(value: object, *, field: str = "value") -> Decimal:
    """Convert a Python Decimal, int, or decimal string to a finite Decimal.

    Rejects bool, float, NaN, and Infinity so strategies and guard requests do
    not introduce binary floating-point rounding drift.
    """
    if isinstance(value, bool):
        raise ValueError(f"{field} must not be bool")
    if isinstance(value, Decimal):
        dec = value
    elif isinstance(value, int):
        dec = Decimal(value)
    elif isinstance(value, str):
        if not _WIRE_DECIMAL_RE.match(value):
            raise ValueError(f"{field} must be a base-10 decimal string: {value!r}")
        try:
            dec = Decimal(value)
        except InvalidOperation as exc:
            raise ValueError(f"{field} is not a valid Decimal: {value!r}") from exc
    else:
        raise TypeError(
            f"{field} must be Decimal, int, or decimal str, got {type(value).__name__}"
        )
    if not dec.is_finite():
        raise ValueError(f"{field} must be finite")
    return dec


def format_decimal(value: object, *, field: str = "value") -> str:
    """Serialize a Decimal, int, or decimal string to canonical base-10 text.

    Strips redundant trailing fractional zeros (e.g. '100.00' -> '100',
    '271.50' -> '271.5'), normalizes '-0' to '0', and never emits exponent form.
    """
    dec = to_decimal(value, field=field)
    if dec == 0:
        return "0"
    rendered = format(dec, "f")
    if "." in rendered:
        rendered = rendered.rstrip("0").rstrip(".")
    if rendered == "-0":
        return "0"
    return rendered
