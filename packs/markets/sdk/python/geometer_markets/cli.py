"""Thin CLI shim locating the bundled or PATH `geometer-markets` Go binary.

Purpose: expose the `geometer-markets` console script for offline local release
wheels (not published to PyPI), backed by the single Go engine binary shipped
inside platform wheels (`geometer_markets/bin/geometer-markets`) or installed
separately on `PATH`.
"""

from __future__ import annotations

import os
from pathlib import Path
import shutil
import subprocess
import sys
from typing import Sequence

BINARY_ENV_VAR = "GEOMETER_MARKETS_BIN"
RELEASES_URL = "https://markets.geometer.dev/releases"


def _platform_binary_name(name: str) -> str:
    if os.name == "nt" and not name.lower().endswith(".exe"):
        return f"{name}.exe"
    return name


def locate_binary(binary: str = "geometer-markets") -> str:
    """Resolve the executable path for the `geometer-markets` Go binary.

    Lookup order:
      1. Explicit file path passed as `binary` (if it contains a path separator).
      2. `GEOMETER_MARKETS_BIN` environment variable (when using default name).
      3. Bundled binary inside `geometer_markets/bin/`.
      4. Executable discovered on `PATH`.
    """
    if os.sep in binary or (os.altsep and os.altsep in binary):
        candidate = Path(binary)
        if candidate.is_file() and os.access(candidate, os.X_OK):
            return str(candidate)
        raise FileNotFoundError(f"geometer-markets binary not executable at {binary!r}")

    if binary == "geometer-markets":
        env_path = os.environ.get(BINARY_ENV_VAR)
        if env_path:
            candidate = Path(env_path)
            if candidate.is_file() and os.access(candidate, os.X_OK):
                return str(candidate)
            raise FileNotFoundError(
                f"{BINARY_ENV_VAR} points to non-executable path {env_path!r}"
            )

    bin_name = _platform_binary_name(binary)
    bundled = Path(__file__).resolve().parent / "bin" / bin_name
    if bundled.is_file():
        if os.access(bundled, os.X_OK):
            return str(bundled)
        raise FileNotFoundError(
            f"bundled binary at {bundled} is not executable; run `chmod +x {bundled}` or reinstall the platform release wheel."
        )

    found = shutil.which(bin_name)
    if found:
        return found

    raise FileNotFoundError(
        f"the {bin_name!r} binary is not bundled in this pure-Python SDK-only wheel and was not found on PATH.\n"
        f"Install the standalone {bin_name} binary from Geometer releases ({RELEASES_URL}) "
        f"or install the platform release wheel for your OS/architecture "
        f"(offline local release artifact, not published to PyPI), "
        f"or set {BINARY_ENV_VAR} to your local binary path."
    )


def main(argv: Sequence[str] | None = None, *, binary: str = "geometer-markets") -> int:
    """Forward CLI arguments directly to the `geometer-markets` Go binary."""
    args = list(sys.argv[1:] if argv is None else argv)
    try:
        bin_path = locate_binary(binary)
    except FileNotFoundError as exc:
        sys.stderr.write(f"geometer-markets: {exc}\n")
        return 1

    completed = subprocess.run([bin_path, *args], check=False)
    return int(completed.returncode)


if __name__ == "__main__":
    raise SystemExit(main())
