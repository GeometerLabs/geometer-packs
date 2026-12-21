"""Python helper invoking the deterministic `geometer-markets backtest` engine.

Purpose: run the Go backtest engine against a strategy file, historical or
synthetic bar dataset, and limits file, returning the deterministic SHA-256
digest and structured summary dictionary.
"""

from __future__ import annotations

from dataclasses import dataclass
import hashlib
import json
from pathlib import Path
import subprocess
from typing import Any, Mapping, Sequence, Union

from .cli import locate_binary

PathLike = Union[str, Path]


@dataclass(frozen=True)
class BacktestResult:
    """Structured outcome of one deterministic `geometer-markets backtest` run."""

    digest: str
    summary: dict[str, Any]
    returncode: int
    stdout: str
    stderr: str


def _canonical_digest(summary: Mapping[str, Any], raw_stdout: str) -> str:
    if isinstance(summary.get("digest"), str) and summary["digest"]:
        return summary["digest"]
    canonical = json.dumps(summary, sort_keys=True, separators=(",", ":"), ensure_ascii=True)
    payload = canonical.encode("utf-8") if summary else raw_stdout.encode("utf-8")
    return hashlib.sha256(payload).hexdigest()


def run_backtest(
    strategy_path: PathLike,
    data_path: PathLike,
    limits_path: PathLike,
    *,
    binary: str = "geometer-markets",
    extra_args: Sequence[str] = (),
    env: Mapping[str, str] | None = None,
) -> BacktestResult:
    """Execute `geometer-markets backtest` and return its digest and summary."""
    strat = Path(strategy_path)
    data = Path(data_path)
    limits = Path(limits_path)

    for label, path in (("strategy_path", strat), ("data_path", data), ("limits_path", limits)):
        if not path.is_file():
            raise FileNotFoundError(f"{label} does not exist: {path}")

    bin_path = locate_binary(binary)
    cmd = [
        bin_path,
        "backtest",
        "--strategy",
        str(strat),
        "--data",
        str(data),
        "--limits",
        str(limits),
        "--format",
        "json",
        *extra_args,
    ]
    proc = subprocess.run(
        cmd,
        capture_output=True,
        text=True,
        env=dict(env) if env is not None else None,
        check=False,
    )
    if proc.returncode != 0:
        detail = proc.stderr.strip() or proc.stdout.strip() or f"exit status {proc.returncode}"
        raise RuntimeError(f"geometer-markets backtest failed: {detail}")

    summary: dict[str, Any] = {}
    text = proc.stdout.strip()
    if text:
        try:
            decoded = json.loads(text)
            if isinstance(decoded, dict):
                summary = decoded
        except json.JSONDecodeError as exc:
            raise RuntimeError(f"backtest emitted non-JSON summary: {exc}") from exc

    digest = _canonical_digest(summary, proc.stdout)
    return BacktestResult(
        digest=digest,
        summary=summary,
        returncode=proc.returncode,
        stdout=proc.stdout,
        stderr=proc.stderr,
    )
