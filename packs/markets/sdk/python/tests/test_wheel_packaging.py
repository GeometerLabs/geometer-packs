"""Tests for pure-stdlib PEP 427 wheel packaging of geometer-markets."""

from __future__ import annotations

import importlib.util
import os
from pathlib import Path
import shutil
import stat
import struct
import subprocess
import sys
import tempfile
import unittest
import zipfile

SDK_DIR = Path(__file__).resolve().parents[1]
REPO_ROOT = SDK_DIR.parents[1]
SCRIPT_PATH = SDK_DIR / "scripts" / "build_wheel.py"


def _load_builder():
    spec = importlib.util.spec_from_file_location("gm_build_wheel", SCRIPT_PATH)
    assert spec is not None and spec.loader is not None
    mod = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(mod)
    return mod


def _extract_wheel_with_modes(wheel_path: Path, dest_dir: Path) -> None:
    with zipfile.ZipFile(wheel_path, "r") as zf:
        for info in zf.infolist():
            target = dest_dir / info.filename
            target.parent.mkdir(parents=True, exist_ok=True)
            target.write_bytes(zf.read(info.filename))
            unix_mode = (info.external_attr >> 16) & 0o777
            if unix_mode:
                os.chmod(target, unix_mode)


class TestWheelPackaging(unittest.TestCase):
    def test_build_verify_and_deterministic_pep427_wheel(self) -> None:
        builder = _load_builder()
        meta = builder.load_pyproject(SDK_DIR)
        version = str(meta["project"]["version"])

        with tempfile.TemporaryDirectory(prefix="gm-whl-test-") as td:
            out1 = Path(td) / "out1"
            out2 = Path(td) / "out2"
            whl1 = builder.build_wheel(SDK_DIR, out1)
            whl2 = builder.build_wheel(SDK_DIR, out2)

            self.assertTrue(whl1.is_file())
            self.assertEqual(whl1.name, f"geometer_markets-{version}-py3-none-any.whl")
            self.assertEqual(whl1.read_bytes(), whl2.read_bytes(), "wheel output must be byte-deterministic")

            # Verify RECORD SHA-256 digests and isolated wheel import.
            builder.verify_wheel(whl1, version)

            with zipfile.ZipFile(whl1, "r") as zf:
                names = set(zf.namelist())
                dist_info = f"geometer_markets-{version}.dist-info"
                self.assertIn("geometer_markets/__init__.py", names)
                self.assertIn("geometer_markets/guard.py", names)
                self.assertIn("geometer_markets/strategy.py", names)
                self.assertIn("geometer_markets/cli.py", names)
                self.assertIn(f"{dist_info}/METADATA", names)
                self.assertIn(f"{dist_info}/WHEEL", names)
                self.assertIn(f"{dist_info}/entry_points.txt", names)
                self.assertIn(f"{dist_info}/LICENSE", names)
                self.assertIn(f"{dist_info}/RECORD", names)
                ep = zf.read(f"{dist_info}/entry_points.txt").decode("utf-8")
                self.assertIn("geometer-markets = geometer_markets.cli:main", ep)
                metadata = zf.read(f"{dist_info}/METADATA").decode("utf-8")
                self.assertIn("Classifier: Private :: Do Not Upload", metadata)
                self.assertIn("not published to PyPI", metadata)

    def test_platform_wheel_bundles_binary_and_executes_version(self) -> None:
        builder = _load_builder()
        meta = builder.load_pyproject(SDK_DIR)
        version = str(meta["project"]["version"])

        with tempfile.TemporaryDirectory(prefix="gm-plat-whl-test-") as td:
            td_path = Path(td)
            bin_name = "geometer-markets.exe" if os.name == "nt" else "geometer-markets"
            built_bin = td_path / bin_name

            go_exe = shutil.which("go")
            app_dir = REPO_ROOT / "app"
            if go_exe and (app_dir / "cmd" / "geometer-markets").is_dir():
                res = subprocess.run(
                    [go_exe, "build", "-o", str(built_bin), "./cmd/geometer-markets"],
                    cwd=str(app_dir),
                    capture_output=True,
                    text=True,
                    check=False,
                )
                self.assertEqual(
                    res.returncode,
                    0,
                    f"go build geometer-markets failed:\nstdout={res.stdout}\nstderr={res.stderr}",
                )
            else:
                built_bin.write_text(
                    f"#!{sys.executable}\nimport sys\nprint('geometer-markets 0.1.0-test', *sys.argv[1:])\n",
                    encoding="utf-8",
                )
                built_bin.chmod(built_bin.stat().st_mode | stat.S_IXUSR)

            out_dir = td_path / "dist"
            whl = builder.build_wheel(SDK_DIR, out_dir, binary_path=built_bin, platform_tag="auto")
            self.assertTrue(whl.is_file())
            self.assertNotIn("-any.whl", whl.name)

            # verify_wheel validates RECORD hashes, Private :: Do Not Upload,
            # isolated import, AND unpacks & runs `geometer-markets --version`.
            builder.verify_wheel(whl, version)

            with zipfile.ZipFile(whl, "r") as zf:
                names = set(zf.namelist())
                dist_info = f"geometer_markets-{version}.dist-info"
                self.assertIn(f"geometer_markets/bin/{bin_name}", names)
                wheel_meta = zf.read(f"{dist_info}/WHEEL").decode("utf-8")
                self.assertIn("Root-Is-Purelib: false", wheel_meta)

            # Explicitly unpack and execute `geometer-markets --version` with
            # empty PATH and unset GEOMETER_MARKETS_BIN.
            unpacked = td_path / "site-packages"
            _extract_wheel_with_modes(whl, unpacked)
            env = dict(os.environ)
            env["PYTHONPATH"] = str(unpacked)
            env["PATH"] = ""
            env.pop("GEOMETER_MARKETS_BIN", None)
            run_res = subprocess.run(
                [
                    sys.executable,
                    "-S",
                    "-c",
                    "import geometer_markets.cli as c; raise SystemExit(c.main(['--version']))",
                ],
                cwd=td,
                env=env,
                capture_output=True,
                text=True,
                check=False,
            )
            self.assertEqual(
                run_res.returncode,
                0,
                f"bundled binary --version failed: exit={run_res.returncode} out={run_res.stdout!r} err={run_res.stderr!r}",
            )
            self.assertIn("geometer-markets", run_res.stdout)

    def test_pure_wheel_missing_binary_gives_crisp_error_not_127(self) -> None:
        builder = _load_builder()
        with tempfile.TemporaryDirectory(prefix="gm-pure-cli-test-") as td:
            td_path = Path(td)
            whl = builder.build_wheel(SDK_DIR, td_path / "dist")
            unpacked = td_path / "site-packages"
            _extract_wheel_with_modes(whl, unpacked)

            env = dict(os.environ)
            env["PYTHONPATH"] = str(unpacked)
            env["PATH"] = ""
            env.pop("GEOMETER_MARKETS_BIN", None)
            run_res = subprocess.run(
                [
                    sys.executable,
                    "-S",
                    "-c",
                    "import geometer_markets.cli as c; raise SystemExit(c.main(['--version']))",
                ],
                cwd=td,
                env=env,
                capture_output=True,
                text=True,
                check=False,
            )
            self.assertEqual(run_res.returncode, 1, "must return crisp exit 1 instead of cryptic 127")
            self.assertNotEqual(run_res.returncode, 127)
            self.assertIn("https://markets.geometer.dev/releases", run_res.stderr)
            self.assertIn("not published to PyPI", run_res.stderr)

    def test_binary_header_inspection_derives_tag_and_rejects_mismatches(self) -> None:
        builder = _load_builder()
        meta = builder.load_pyproject(SDK_DIR)
        version = str(meta["project"]["version"])

        def make_macho64(cputype: int) -> bytes:
            return b"\xcf\xfa\xed\xfe" + struct.pack("<I", cputype) + b"\x00" * 32

        def make_macho_universal(cputypes: list[int]) -> bytes:
            buf = bytearray(b"\xca\xfe\xba\xbe" + struct.pack(">I", len(cputypes)))
            for ct in cputypes:
                buf.extend(struct.pack(">I", ct) + b"\x00" * 16)
            return bytes(buf)

        def make_elf64(e_machine: int, little_endian: bool = True) -> bytes:
            buf = bytearray(64)
            buf[0:4] = b"\x7fELF"
            buf[4] = 2  # ELFCLASS64
            buf[5] = 1 if little_endian else 2
            endian = "<" if little_endian else ">"
            struct.pack_into(endian + "H", buf, 18, e_machine)
            return bytes(buf)

        def make_pe(machine: int) -> bytes:
            pe_off = 0x80
            buf = bytearray(pe_off + 24)
            buf[0:2] = b"MZ"
            struct.pack_into("<I", buf, 0x3C, pe_off)
            buf[pe_off : pe_off + 4] = b"PE\x00\x00"
            struct.pack_into("<H", buf, pe_off + 4, machine)
            return bytes(buf)

        cases = [
            ("macho_arm64", make_macho64(0x0100000C), "darwin", "arm64", "macosx_11_0_arm64", "geometer-markets"),
            ("macho_amd64", make_macho64(0x01000007), "darwin", "amd64", "macosx_10_15_x86_64", "geometer-markets"),
            ("macho_univ2", make_macho_universal([0x0100000C, 0x01000007]), "darwin", "universal2", "macosx_11_0_universal2", "geometer-markets"),
            ("elf_amd64", make_elf64(62), "linux", "amd64", "linux_x86_64", "geometer-markets"),
            ("elf_arm64", make_elf64(183), "linux", "arm64", "linux_aarch64", "geometer-markets"),
            ("pe_amd64", make_pe(0x8664), "windows", "amd64", "win_amd64", "geometer-markets.exe"),
            ("pe_arm64", make_pe(0xAA64), "windows", "arm64", "win_arm64", "geometer-markets.exe"),
        ]

        with tempfile.TemporaryDirectory(prefix="gm-hdr-test-") as td:
            td_path = Path(td)
            for label, payload, want_os, want_arch, want_tag, want_bin_name in cases:
                bin_file = td_path / f"{label}.bin"
                bin_file.write_bytes(payload)

                detected = builder.inspect_binary_target(bin_file)
                self.assertEqual((detected.os_family, detected.arch), (want_os, want_arch), label)

                # --platform-tag auto derives from the binary header (never host sysconfig).
                whl = builder.build_wheel(
                    SDK_DIR,
                    td_path / f"out_{label}",
                    binary_path=bin_file,
                    platform_tag="auto",
                    target=f"{want_os}/{want_arch}",
                )
                self.assertEqual(whl.name, f"geometer_markets-{version}-py3-none-{want_tag}.whl")
                with zipfile.ZipFile(whl, "r") as zf:
                    self.assertIn(f"geometer_markets/bin/{want_bin_name}", set(zf.namelist()))

            # Mismatched --platform-tag MUST fail loudly!
            elf_amd64 = td_path / "elf_amd64.bin"
            with self.assertRaises(ValueError):
                builder.build_wheel(SDK_DIR, td_path / "bad1", binary_path=elf_amd64, platform_tag="macosx_11_0_arm64")
            with self.assertRaises(ValueError):
                builder.build_wheel(SDK_DIR, td_path / "bad2", binary_path=elf_amd64, platform_tag="linux_aarch64")
            with self.assertRaises(ValueError):
                builder.build_wheel(SDK_DIR, td_path / "bad3", binary_path=elf_amd64, platform_tag="any")
            with self.assertRaises(ValueError):
                builder.build_wheel(SDK_DIR, td_path / "bad4", binary_path=elf_amd64, platform_tag="auto", target="darwin/arm64")

            # Explicit compatible manylinux tag succeeds for Linux ELF amd64 binary.
            ml_whl = builder.build_wheel(
                SDK_DIR,
                td_path / "ok_ml",
                binary_path=elf_amd64,
                platform_tag="manylinux_2_17_x86_64",
                target="linux/amd64",
            )
            self.assertEqual(ml_whl.name, f"geometer_markets-{version}-py3-none-manylinux_2_17_x86_64.whl")

            # Non-binary / garbage file MUST fail loudly!
            text_file = td_path / "not_a_binary.txt"
            text_file.write_text("#!/bin/sh\necho hi\n", encoding="utf-8")
            with self.assertRaises(ValueError):
                builder.build_wheel(SDK_DIR, td_path / "bad5", binary_path=text_file, platform_tag="auto")


if __name__ == "__main__":
    unittest.main()
