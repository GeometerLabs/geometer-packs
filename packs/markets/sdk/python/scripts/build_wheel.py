#!/usr/bin/env python3
"""Pure standard-library PEP 427 wheel builder and verifier for geometer-markets.

Builds deterministic offline local release `.whl` archives (marked
`Private :: Do Not Upload` — not published to PyPI) directly from
`sdk/python/pyproject.toml` and `sdk/python/geometer_markets/` with valid
`METADATA`, `WHEEL`, `entry_points.txt`, `LICENSE`, and SHA-256 `RECORD`
digests — requiring zero third-party build packages or network access.

Pass `--binary <path>` to bundle a compiled `geometer-markets` Go binary inside
`geometer_markets/bin/` as a platform release wheel.

Usage:
    python3 sdk/python/scripts/build_wheel.py --binary dist/bin/geometer-markets --platform-tag auto --out dist/python --verify
"""

from __future__ import annotations

import argparse
import base64
import csv
import hashlib
import io
import os
from pathlib import Path
import platform
import re
import stat
import struct
import subprocess
import sys
import tempfile
from typing import NamedTuple
import zipfile

try:
    import tomllib  # Python 3.11+
except ModuleNotFoundError:  # pragma: no cover - Python 3.10 fallback
    tomllib = None

FIXED_ZIP_TIME = (2026, 12, 8, 0, 0, 0)


def _fallback_parse_pyproject(raw: str) -> dict:
    """Minimal stdlib TOML reader for Python 3.10 compatibility."""
    data: dict = {"project": {"scripts": {}, "urls": {}, "classifiers": [], "keywords": [], "authors": []}}
    section = ""
    in_list_key = ""
    for raw_line in raw.splitlines():
        line = raw_line.split("#", 1)[0].strip()
        if not line:
            continue
        if line.startswith("[") and line.endswith("]"):
            section = line[1:-1].strip()
            in_list_key = ""
            continue
        if in_list_key:
            vals = re.findall(r'"([^"]+)"', line)
            data["project"][in_list_key].extend(vals)
            if "]" in line:
                in_list_key = ""
            continue
        if "=" not in line:
            continue
        key, rhs = [p.strip() for p in line.split("=", 1)]
        if section == "project":
            if rhs.startswith("["):
                vals = re.findall(r'"([^"]+)"', rhs)
                if key in ("classifiers", "keywords"):
                    data["project"][key].extend(vals)
                    if "]" not in rhs:
                        in_list_key = key
            elif rhs.startswith('"') and rhs.endswith('"'):
                data["project"][key] = rhs[1:-1]
        elif section == "project.scripts" and rhs.startswith('"') and rhs.endswith('"'):
            data["project"]["scripts"][key] = rhs[1:-1]
        elif section == "project.urls" and rhs.startswith('"') and rhs.endswith('"'):
            data["project"]["urls"][key] = rhs[1:-1]
    return data


def load_pyproject(sdk_dir: Path) -> dict:
    pyproject_path = sdk_dir / "pyproject.toml"
    raw_bytes = pyproject_path.read_bytes()
    if tomllib is not None:
        return tomllib.loads(raw_bytes.decode("utf-8"))
    return _fallback_parse_pyproject(raw_bytes.decode("utf-8"))


def normalize_dist_name(name: str) -> str:
    return re.sub(r"[-_.]+", "_", name).lower()


class BinaryTarget(NamedTuple):
    os_family: str      # "darwin", "linux", "windows"
    arch: str           # "arm64", "amd64", "universal2", "386", "arm"
    binary_format: str  # "mach-o", "mach-o-universal", "elf", "pe"


_MACHO_CPU_TYPES = {
    0x0100000C: "arm64",  # CPU_TYPE_ARM64
    0x01000007: "amd64",  # CPU_TYPE_X86_64
    0x00000007: "386",    # CPU_TYPE_X86
}

_ELF_MACHINES = {
    62: "amd64",   # EM_X86_64
    183: "arm64",  # EM_AARCH64
    3: "386",      # EM_386
    40: "arm",     # EM_ARM
}

_PE_MACHINES = {
    0x8664: "amd64",  # IMAGE_FILE_MACHINE_AMD64
    0xAA64: "arm64",  # IMAGE_FILE_MACHINE_ARM64
    0x014C: "386",    # IMAGE_FILE_MACHINE_I386
}

_TARGET_TO_PLATFORM_TAG = {
    ("darwin", "arm64"): "macosx_11_0_arm64",
    ("darwin", "amd64"): "macosx_10_15_x86_64",
    ("darwin", "universal2"): "macosx_11_0_universal2",
    ("linux", "amd64"): "linux_x86_64",
    ("linux", "arm64"): "linux_aarch64",
    ("linux", "386"): "linux_i686",
    ("linux", "arm"): "linux_armv7l",
    ("windows", "amd64"): "win_amd64",
    ("windows", "arm64"): "win_arm64",
    ("windows", "386"): "win32",
}


def inspect_binary_bytes(data: bytes, label: str = "<binary>") -> BinaryTarget:
    """Inspect Mach-O, ELF, or PE/COFF binary headers to determine exact OS & arch."""
    if len(data) < 4:
        raise ValueError(f"Binary {label} is too short ({len(data)} bytes) to contain a valid executable header")

    magic4 = data[:4]

    # 1. Mach-O 64-bit (macOS)
    if magic4 in (b"\xcf\xfa\xed\xfe", b"\xfe\xed\xfa\xcf"):
        if len(data) < 8:
            raise ValueError(f"Truncated Mach-O header in {label}")
        endian = "<" if magic4 == b"\xcf\xfa\xed\xfe" else ">"
        cputype = struct.unpack_from(endian + "I", data, 4)[0]
        arch = _MACHO_CPU_TYPES.get(cputype)
        if arch is None:
            raise ValueError(f"Unsupported Mach-O CPU type 0x{cputype:08x} in {label}")
        return BinaryTarget("darwin", arch, "mach-o")

    # 2. Mach-O Universal / Fat binary (macOS)
    if magic4 in (b"\xca\xfe\xba\xbe", b"\xbe\xba\xfe\xca"):
        if len(data) < 8:
            raise ValueError(f"Truncated Mach-O universal header in {label}")
        endian = ">" if magic4 == b"\xca\xfe\xba\xbe" else "<"
        nfat_arch = struct.unpack_from(endian + "I", data, 4)[0]
        if nfat_arch < 1 or nfat_arch > 16 or len(data) < 8 + nfat_arch * 20:
            raise ValueError(f"Invalid Mach-O universal header (nfat_arch={nfat_arch}) in {label}")
        archs: set[str] = set()
        for i in range(nfat_arch):
            cputype = struct.unpack_from(endian + "I", data, 8 + i * 20)[0]
            arch = _MACHO_CPU_TYPES.get(cputype)
            if arch is None:
                raise ValueError(f"Unsupported Mach-O universal CPU type 0x{cputype:08x} in {label}")
            archs.add(arch)
        if archs == {"arm64", "amd64"}:
            return BinaryTarget("darwin", "universal2", "mach-o-universal")
        if len(archs) == 1:
            return BinaryTarget("darwin", next(iter(archs)), "mach-o")
        raise ValueError(f"Unsupported Mach-O universal architecture set {sorted(archs)} in {label}")

    # 3. ELF (Linux)
    if magic4 == b"\x7fELF":
        if len(data) < 20:
            raise ValueError(f"Truncated ELF header in {label}")
        ei_data = data[5]
        if ei_data == 1:
            endian = "<"
        elif ei_data == 2:
            endian = ">"
        else:
            raise ValueError(f"Invalid ELF endianness marker {ei_data} in {label}")
        e_machine = struct.unpack_from(endian + "H", data, 18)[0]
        arch = _ELF_MACHINES.get(e_machine)
        if arch is None:
            raise ValueError(f"Unsupported ELF e_machine {e_machine} in {label}")
        return BinaryTarget("linux", arch, "elf")

    # 4. PE / COFF (Windows)
    if data[:2] == b"MZ":
        if len(data) < 0x40:
            raise ValueError(f"Truncated DOS/PE header in {label}")
        pe_offset = struct.unpack_from("<I", data, 0x3C)[0]
        if pe_offset + 6 > len(data):
            raise ValueError(f"PE header offset 0x{pe_offset:x} exceeds binary size in {label}")
        if data[pe_offset : pe_offset + 4] != b"PE\x00\x00":
            raise ValueError(f"Missing PE signature at offset 0x{pe_offset:x} in {label}")
        machine = struct.unpack_from("<H", data, pe_offset + 4)[0]
        arch = _PE_MACHINES.get(machine)
        if arch is None:
            raise ValueError(f"Unsupported PE COFF machine 0x{machine:04x} in {label}")
        return BinaryTarget("windows", arch, "pe")

    raise ValueError(
        f"Unrecognized executable binary header in {label} (magic={magic4.hex()}); "
        "expected Mach-O (macOS), ELF (Linux), or PE/COFF (Windows)"
    )


def inspect_binary_target(binary_path: Path) -> BinaryTarget:
    """Read a compiled binary's header and identify its exact OS & architecture."""
    with binary_path.open("rb") as fh:
        head = fh.read(4096)
        if head[:2] == b"MZ" and len(head) >= 0x40:
            pe_offset = struct.unpack_from("<I", head, 0x3C)[0]
            if pe_offset + 6 > len(head):
                fh.seek(0)
                head = fh.read(pe_offset + 64)
    return inspect_binary_bytes(head, label=str(binary_path))


def parse_target_spec(target: str) -> tuple[str, str]:
    """Parse an explicit target string like 'linux/amd64' or 'darwin/arm64'."""
    cleaned = target.strip().lower().replace("-", "/")
    parts = [p for p in cleaned.split("/") if p]
    if len(parts) != 2:
        raise ValueError(f"Invalid --target {target!r}; expected '<os>/<arch>' (e.g. linux/amd64, darwin/arm64, windows/amd64)")
    raw_os, raw_arch = parts
    os_map = {
        "darwin": "darwin",
        "macos": "darwin",
        "macosx": "darwin",
        "osx": "darwin",
        "linux": "linux",
        "windows": "windows",
        "win": "windows",
    }
    arch_map = {
        "arm64": "arm64",
        "aarch64": "arm64",
        "amd64": "amd64",
        "x86_64": "amd64",
        "x64": "amd64",
        "universal2": "universal2",
        "386": "386",
        "i686": "386",
        "x86": "386",
        "arm": "arm",
        "armv7l": "arm",
    }
    norm_os = os_map.get(raw_os)
    norm_arch = arch_map.get(raw_arch)
    if norm_os is None or norm_arch is None:
        raise ValueError(f"Unsupported --target {target!r} (os={raw_os!r}, arch={raw_arch!r})")
    if (norm_os, norm_arch) not in _TARGET_TO_PLATFORM_TAG:
        raise ValueError(f"Unsupported target combination {norm_os}/{norm_arch}")
    return norm_os, norm_arch


def platform_tag_for_target(os_family: str, arch: str) -> str:
    tag = _TARGET_TO_PLATFORM_TAG.get((os_family, arch))
    if tag is None:
        raise ValueError(f"No PEP 425 platform tag mapping for {os_family}/{arch}")
    return tag


def parse_platform_tag_target(platform_tag: str) -> tuple[str, str]:
    """Extract (os_family, arch) from a PEP 425 platform tag."""
    tag = re.sub(r"[-.]+", "_", platform_tag.strip().lower())
    if tag == "any":
        raise ValueError("Platform tag 'any' is invalid for a wheel bundling a native executable binary")
    if tag == "win32":
        return ("windows", "386")
    if tag == "win_amd64":
        return ("windows", "amd64")
    if tag == "win_arm64":
        return ("windows", "arm64")

    if tag.startswith("macosx_"):
        os_family = "darwin"
    elif tag.startswith(("linux_", "manylinux", "musllinux")):
        os_family = "linux"
    else:
        raise ValueError(f"Unrecognized PEP 425 platform tag {platform_tag!r} for binary cross-check")

    if tag.endswith("_universal2"):
        return (os_family, "universal2")
    if tag.endswith(("_arm64", "_aarch64")):
        return (os_family, "arm64")
    if tag.endswith(("_x86_64", "_amd64")):
        return (os_family, "amd64")
    if tag.endswith(("_i686", "_i386")):
        return (os_family, "386")
    if tag.endswith("_armv7l"):
        return (os_family, "arm")
    raise ValueError(f"Unrecognized architecture suffix in PEP 425 platform tag {platform_tag!r}")


def host_target() -> tuple[str, str]:
    sys_os = sys.platform.lower()
    if sys_os == "darwin":
        os_family = "darwin"
    elif sys_os.startswith("linux"):
        os_family = "linux"
    elif sys_os in ("win32", "cygwin", "msys"):
        os_family = "windows"
    else:
        os_family = sys_os

    mach = platform.machine().lower()
    arch_map = {
        "arm64": "arm64",
        "aarch64": "arm64",
        "x86_64": "amd64",
        "amd64": "amd64",
        "i386": "386",
        "i686": "386",
        "x86": "386",
        "armv7l": "arm",
    }
    return os_family, arch_map.get(mach, mach)


def binary_matches_host(target: BinaryTarget) -> bool:
    h_os, h_arch = host_target()
    if target.os_family != h_os:
        return False
    if target.arch == "universal2" and h_os == "darwin" and h_arch in ("arm64", "amd64"):
        return True
    return target.arch == h_arch


def sha256_b64_nopad(data: bytes) -> str:
    digest = hashlib.sha256(data).digest()
    return base64.urlsafe_b64encode(digest).rstrip(b"=").decode("ascii")


def build_metadata(project: dict, readme_text: str) -> str:
    lines = [
        "Metadata-Version: 2.1",
        f"Name: {project['name']}",
        f"Version: {project['version']}",
    ]
    if project.get("description"):
        lines.append(f"Summary: {project['description']}")
    urls = project.get("urls") or {}
    if urls.get("Homepage"):
        lines.append(f"Home-page: {urls['Homepage']}")
    authors = project.get("authors") or []
    author_names = [a.get("name", "") for a in authors if isinstance(a, dict) and a.get("name")]
    if author_names:
        lines.append(f"Author: {', '.join(author_names)}")
    lic = project.get("license")
    if isinstance(lic, dict):
        lic_str = lic.get("text") or lic.get("file") or ""
    else:
        lic_str = str(lic or "")
    if lic_str:
        lines.append(f"License: {lic_str}")
    for label, url in sorted(urls.items()):
        lines.append(f"Project-URL: {label}, {url}")
    keywords = project.get("keywords") or []
    if keywords:
        lines.append(f"Keywords: {','.join(keywords)}")
    classifiers = list(project.get("classifiers") or [])
    if "Private :: Do Not Upload" not in classifiers:
        classifiers.insert(0, "Private :: Do Not Upload")
    for clf in classifiers:
        lines.append(f"Classifier: {clf}")
    if project.get("requires-python"):
        lines.append(f"Requires-Python: {project['requires-python']}")
    for dep in project.get("dependencies") or []:
        lines.append(f"Requires-Dist: {dep}")
    lines.append("Description-Content-Type: text/markdown")
    lines.append("")
    lines.append(readme_text.rstrip("\n") + "\n")
    return "\n".join(lines)


def build_wheel_file(tag: str, purelib: bool) -> str:
    return "\n".join(
        [
            "Wheel-Version: 1.0",
            "Generator: geometer-markets-build-wheel (1.0)",
            f"Root-Is-Purelib: {'true' if purelib else 'false'}",
            f"Tag: {tag}",
            "",
        ]
    )


def build_entry_points(scripts: dict[str, str]) -> str:
    if not scripts:
        return ""
    lines = ["[console_scripts]"]
    for name, target in sorted(scripts.items()):
        lines.append(f"{name} = {target}")
    lines.append("")
    return "\n".join(lines)


def build_wheel(
    sdk_dir: Path,
    out_dir: Path,
    *,
    binary_path: Path | None = None,
    platform_tag: str = "any",
    target: str | None = None,
) -> Path:
    meta = load_pyproject(sdk_dir)
    project = meta["project"]
    dist_name = normalize_dist_name(project["name"])
    version = str(project["version"])

    resolved_platform_tag = platform_tag.strip()
    if binary_path is not None:
        if not binary_path.is_file():
            raise FileNotFoundError(f"Bundled binary missing: {binary_path}")
        detected = inspect_binary_target(binary_path)

        if target:
            target_os, target_arch = parse_target_spec(target)
            if (target_os, target_arch) != (detected.os_family, detected.arch):
                raise ValueError(
                    f"Target mismatch: --target specifies {target_os}/{target_arch}, "
                    f"but binary {binary_path} is {detected.binary_format} {detected.os_family}/{detected.arch}"
                )

        if resolved_platform_tag in ("", "auto"):
            resolved_platform_tag = platform_tag_for_target(detected.os_family, detected.arch)
        else:
            tag_os, tag_arch = parse_platform_tag_target(resolved_platform_tag)
            if (tag_os, tag_arch) != (detected.os_family, detected.arch):
                raise ValueError(
                    f"Platform tag mismatch: --platform-tag {resolved_platform_tag!r} targets {tag_os}/{tag_arch}, "
                    f"but binary {binary_path} is {detected.binary_format} {detected.os_family}/{detected.arch}"
                )
            resolved_platform_tag = re.sub(r"[-.]+", "_", resolved_platform_tag.lower())
    else:
        if target:
            raise ValueError("--target cannot be set without --binary")
        if resolved_platform_tag in ("", "auto"):
            resolved_platform_tag = "any"

    purelib = binary_path is None and resolved_platform_tag == "any"
    wheel_tag = f"py3-none-{resolved_platform_tag}"
    wheel_filename = f"{dist_name}-{version}-{wheel_tag}.whl"
    dist_info = f"{dist_name}-{version}.dist-info"

    pkg_root = sdk_dir / "geometer_markets"
    if not pkg_root.is_dir():
        raise FileNotFoundError(f"Package directory missing: {pkg_root}")

    entries: list[tuple[str, bytes, int]] = []
    for path in sorted(pkg_root.rglob("*")):
        if not path.is_file():
            continue
        if "__pycache__" in path.parts or path.suffix in (".pyc", ".pyo"):
            continue
        rel = path.relative_to(sdk_dir).as_posix()
        entries.append((rel, path.read_bytes(), 0o644))

    if binary_path is not None:
        bin_name = "geometer-markets.exe" if detected.os_family == "windows" else "geometer-markets"
        entries.append((f"geometer_markets/bin/{bin_name}", binary_path.read_bytes(), 0o755))

    readme_path = sdk_dir / str(project.get("readme", "README.md"))
    readme_text = readme_path.read_text(encoding="utf-8") if readme_path.is_file() else ""
    metadata_bytes = build_metadata(project, readme_text).encode("utf-8")
    wheel_bytes = build_wheel_file(wheel_tag, purelib).encode("utf-8")

    entries.append((f"{dist_info}/METADATA", metadata_bytes, 0o644))
    entries.append((f"{dist_info}/WHEEL", wheel_bytes, 0o644))

    scripts = project.get("scripts") or {}
    if scripts:
        ep_bytes = build_entry_points(scripts).encode("utf-8")
        entries.append((f"{dist_info}/entry_points.txt", ep_bytes, 0o644))

    license_path = sdk_dir / "LICENSE"
    if license_path.is_file():
        entries.append((f"{dist_info}/LICENSE", license_path.read_bytes(), 0o644))

    entries.sort(key=lambda item: item[0])

    # Build PEP 427 RECORD with exact sha256=<b64>,<size> for every archive member.
    record_buf = io.StringIO()
    writer = csv.writer(record_buf, lineterminator="\n")
    for arcname, payload, _mode in entries:
        writer.writerow([arcname, f"sha256={sha256_b64_nopad(payload)}", str(len(payload))])
    record_arcname = f"{dist_info}/RECORD"
    writer.writerow([record_arcname, "", ""])
    record_bytes = record_buf.getvalue().encode("utf-8")

    out_dir.mkdir(parents=True, exist_ok=True)
    wheel_path = out_dir / wheel_filename
    with zipfile.ZipFile(wheel_path, "w", compression=zipfile.ZIP_DEFLATED) as zf:
        for arcname, payload, mode in entries + [(record_arcname, record_bytes, 0o644)]:
            zi = zipfile.ZipInfo(filename=arcname, date_time=FIXED_ZIP_TIME)
            zi.compress_type = zipfile.ZIP_DEFLATED
            zi.external_attr = (stat.S_IFREG | mode) << 16
            zf.writestr(zi, payload)

    return wheel_path


def verify_wheel(wheel_path: Path, expected_version: str) -> None:
    if not wheel_path.is_file():
        raise FileNotFoundError(f"Wheel file not found: {wheel_path}")

    with zipfile.ZipFile(wheel_path, "r") as zf:
        names = set(zf.namelist())
        record_names = [n for n in names if n.endswith(".dist-info/RECORD")]
        if len(record_names) != 1:
            raise ValueError(f"Expected exactly one .dist-info/RECORD, found {record_names}")
        record_name = record_names[0]
        dist_info_prefix = record_name.rsplit("/", 1)[0]

        for required in ("METADATA", "WHEEL", "entry_points.txt", "LICENSE"):
            req_path = f"{dist_info_prefix}/{required}"
            if req_path not in names:
                raise ValueError(f"Missing required dist-info file: {req_path}")

        metadata_text = zf.read(f"{dist_info_prefix}/METADATA").decode("utf-8")
        if "Classifier: Private :: Do Not Upload" not in metadata_text:
            raise ValueError("Wheel METADATA must include 'Classifier: Private :: Do Not Upload' (offline local release artifact, not published to PyPI)")

        bundled_bins = sorted(n for n in names if n.startswith("geometer_markets/bin/"))
        wheel_text = zf.read(f"{dist_info_prefix}/WHEEL").decode("utf-8")
        tag_lines = [ln.split(":", 1)[1].strip() for ln in wheel_text.splitlines() if ln.startswith("Tag:")]
        if len(tag_lines) != 1:
            raise ValueError(f"Expected exactly one Tag in WHEEL, found {tag_lines!r}")
        wheel_plat_tag = tag_lines[0].split("-", 2)[-1]
        bundled_targets: list[BinaryTarget] = []
        for bname in bundled_bins:
            btarget = inspect_binary_bytes(zf.read(bname), label=bname)
            tag_os, tag_arch = parse_platform_tag_target(wheel_plat_tag)
            if (tag_os, tag_arch) != (btarget.os_family, btarget.arch):
                raise ValueError(
                    f"Wheel Tag platform {wheel_plat_tag!r} ({tag_os}/{tag_arch}) does not match "
                    f"bundled binary {bname} ({btarget.binary_format} {btarget.os_family}/{btarget.arch})"
                )
            bundled_targets.append(btarget)

        record_text = zf.read(record_name).decode("utf-8")
        rows = list(csv.reader(io.StringIO(record_text)))
        listed: set[str] = set()
        for row in rows:
            if len(row) != 3:
                raise ValueError(f"Malformed RECORD row: {row!r}")
            arcname, digest_field, size_field = row
            listed.add(arcname)
            if arcname == record_name:
                if digest_field != "" or size_field != "":
                    raise ValueError("RECORD self-entry must leave hash and size blank")
                continue
            if arcname not in names:
                raise ValueError(f"RECORD lists missing archive file: {arcname}")
            payload = zf.read(arcname)
            want_digest = f"sha256={sha256_b64_nopad(payload)}"
            if digest_field != want_digest:
                raise ValueError(f"Digest mismatch for {arcname}: got {digest_field}, want {want_digest}")
            if size_field != str(len(payload)):
                raise ValueError(f"Size mismatch for {arcname}: got {size_field}, want {len(payload)}")

        missing_from_record = names - listed
        if missing_from_record:
            raise ValueError(f"Files absent from RECORD: {sorted(missing_from_record)}")

    # Verify importing `geometer_markets` directly from the built `.whl` inside
    # an isolated subprocess (no repo directory on sys.path).
    with tempfile.TemporaryDirectory(prefix="gm-whl-verify-") as tmpdir:
        env = dict(os.environ)
        env["PYTHONPATH"] = str(wheel_path.resolve())
        probe = (
            "import sys, geometer_markets, geometer_markets.cli as gm_cli; "
            f"assert geometer_markets.__version__ == {expected_version!r}, geometer_markets.__version__; "
            "assert '.whl' in geometer_markets.__file__, geometer_markets.__file__; "
            "assert hasattr(geometer_markets, 'GuardClient'); "
            "assert hasattr(geometer_markets, 'Strategy'); "
            "assert hasattr(geometer_markets, 'run_backtest'); "
            "assert callable(gm_cli.main); "
            "print(geometer_markets.__file__)"
        )
        completed = subprocess.run(
            [sys.executable, "-S", "-c", probe],
            cwd=tmpdir,
            env=env,
            capture_output=True,
            text=True,
            check=False,
        )
        if completed.returncode != 0:
            raise RuntimeError(
                f"Isolated wheel import verification failed (exit {completed.returncode}):\n"
                f"stdout: {completed.stdout}\nstderr: {completed.stderr}"
            )

    # When a platform wheel bundles a compiled binary matching the current host,
    # unpack the wheel preserving file permissions (matching pip install) and
    # verify that the console script shim executes `geometer-markets --version`
    # cleanly with an empty PATH and unset GEOMETER_MARKETS_BIN.
    if bundled_bins and all(binary_matches_host(bt) for bt in bundled_targets):
        with tempfile.TemporaryDirectory(prefix="gm-whl-bin-verify-") as unpack_dir:
            unpack_root = Path(unpack_dir)
            with zipfile.ZipFile(wheel_path, "r") as zf:
                for info in zf.infolist():
                    dest = unpack_root / info.filename
                    dest.parent.mkdir(parents=True, exist_ok=True)
                    dest.write_bytes(zf.read(info.filename))
                    unix_mode = (info.external_attr >> 16) & 0o777
                    if unix_mode:
                        os.chmod(dest, unix_mode)

            env = dict(os.environ)
            env["PYTHONPATH"] = str(unpack_root.resolve())
            env["PATH"] = ""
            env.pop("GEOMETER_MARKETS_BIN", None)
            bin_probe = (
                "import geometer_markets.cli as gm_cli; "
                "raise SystemExit(gm_cli.main(['--version']))"
            )
            completed = subprocess.run(
                [sys.executable, "-S", "-c", bin_probe],
                cwd=unpack_dir,
                env=env,
                capture_output=True,
                text=True,
                check=False,
            )
            if completed.returncode != 0 or "geometer-markets" not in completed.stdout:
                raise RuntimeError(
                    f"Bundled wheel binary verification failed (exit {completed.returncode}):\n"
                    f"stdout: {completed.stdout}\nstderr: {completed.stderr}"
                )


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description="Build and verify PEP 427 wheel for geometer-markets.")
    parser.add_argument(
        "--sdk-dir",
        type=Path,
        default=Path(__file__).resolve().parents[1],
        help="Path to sdk/python directory",
    )
    parser.add_argument(
        "--out",
        type=Path,
        default=Path(__file__).resolve().parents[3] / "dist" / "python",
        help="Output directory for built .whl file",
    )
    parser.add_argument(
        "--binary",
        type=Path,
        default=None,
        help="Optional geometer-markets Go binary to bundle inside geometer_markets/bin/",
    )
    parser.add_argument(
        "--platform-tag",
        default="auto",
        help="PEP 425 platform tag (default: auto — derived from --binary header when set, 'any' for SDK-only wheel)",
    )
    parser.add_argument(
        "--target",
        default=None,
        help="Optional explicit target '<os>/<arch>' (e.g. linux/amd64, darwin/arm64, windows/amd64) cross-checked against --binary header",
    )
    parser.add_argument(
        "--verify",
        action="store_true",
        help="Verify PEP 427 RECORD SHA-256 digests and isolated import from the built wheel",
    )
    args = parser.parse_args(argv)

    meta = load_pyproject(args.sdk_dir)
    expected_version = str(meta["project"]["version"])
    wheel_path = build_wheel(
        args.sdk_dir,
        args.out,
        binary_path=args.binary,
        platform_tag=args.platform_tag,
        target=args.target,
    )
    print(f"Built wheel: {wheel_path}")
    if args.verify:
        verify_wheel(wheel_path, expected_version)
        print(f"Verified PEP 427 RECORD digests and isolated import: {wheel_path.name}")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
