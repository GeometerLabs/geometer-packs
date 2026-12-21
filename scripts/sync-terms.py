#!/usr/bin/env python3
"""Deterministically sync and verify Geometer Software + Agents legal terms.

Reads `../docs/legal/terms/{common-terms.md,agents-terms.md}`, strips any
`[square bracket]` owner/lawyer review notes identically to
`bundle/panel/terms.ts:stripBracketNotes`, and keeps `RAW_COMMON_TERMS` and
`RAW_AGENTS_TERMS` in `bundle/panel/terms.ts` byte-for-byte identical to the
canonical legal docs.

With `--check`, fails closed (exit 2) if `docs/legal/terms` is missing unless
`GEOMETER_ALLOW_MISSING_LEGAL_DOCS=1` is explicitly set.
"""

from __future__ import annotations

import argparse
import hashlib
import os
from pathlib import Path
import re
import sys

_BEGIN_MARKER = "// BEGIN GENERATED TERMS (scripts/sync-terms.py)\n"
_END_MARKER = "\n// END GENERATED TERMS (scripts/sync-terms.py)"

_BRACKET_BEFORE_LIST_RE = re.compile(r"\n\n[ \t]*\[[^\]]*\]\n(?=- )")
_BRACKET_NOTE_RE = re.compile(r"[ \t]*\[[^\]]*\]")
_MULTI_BLANK_RE = re.compile(r"\n{3,}")
_VERSION_RE = re.compile(r'export const SOFTWARE_TERMS_VERSION = "([^"]+)";')
_COMMON_LIT_RE = re.compile(r"const RAW_COMMON_TERMS = `((?:\\.|[^`\\])*)`;", re.DOTALL)
_AGENTS_LIT_RE = re.compile(r"const RAW_AGENTS_TERMS = `((?:\\.|[^`\\])*)`;", re.DOTALL)


def strip_bracket_notes(markdown: str) -> str:
    """Mirror `bundle/panel/terms.ts:stripBracketNotes` identically."""
    without_notes = markdown.replace("\r\n", "\n")
    without_notes = _BRACKET_BEFORE_LIST_RE.sub("\n", without_notes)
    without_notes = _BRACKET_NOTE_RE.sub("", without_notes)
    lines = [line.rstrip(" \t") for line in without_notes.split("\n")]
    joined = "\n".join(lines)
    joined = _MULTI_BLANK_RE.sub("\n\n", joined)
    return joined.strip()


def escape_ts_template_literal(text: str) -> str:
    return text.replace("\\", "\\\\").replace("`", "\\`").replace("${", "\\${")


def unescape_ts_template_literal(raw: str) -> str:
    out: list[str] = []
    i = 0
    n = len(raw)
    while i < n:
        if raw[i] == "\\" and i + 1 < n:
            nxt = raw[i + 1]
            if nxt in ("\\", "`", "$"):
                out.append(nxt)
                i += 2
                continue
        out.append(raw[i])
        i += 1
    return "".join(out)


def render_combined_terms(common_text: str, agents_text: str) -> str:
    return f"{common_text}\n\n---\n\n{agents_text}"


def sha256_hex(text: str) -> str:
    return hashlib.sha256(text.encode("utf-8")).hexdigest()


def render_generated_block(common_text: str, agents_text: str) -> str:
    common_lit = escape_ts_template_literal(common_text)
    agents_lit = escape_ts_template_literal(agents_text)
    return (
        f"const RAW_COMMON_TERMS = `{common_lit}`;\n"
        "\n"
        f"const RAW_AGENTS_TERMS = `{agents_lit}`;"
    )


def update_terms_ts_source(ts_src: str, common_text: str, agents_text: str) -> str:
    start = ts_src.find(_BEGIN_MARKER)
    if start == -1:
        raise ValueError("could not find BEGIN GENERATED TERMS marker in bundle/panel/terms.ts")
    body_start = start + len(_BEGIN_MARKER)
    end = ts_src.find(_END_MARKER, body_start)
    if end == -1:
        raise ValueError("could not find END GENERATED TERMS marker in bundle/panel/terms.ts")
    return ts_src[:body_start] + render_generated_block(common_text, agents_text) + ts_src[end:]


def extract_embedded_terms(ts_src: str) -> tuple[str, str, str]:
    ver_match = _VERSION_RE.search(ts_src)
    if ver_match is None:
        raise ValueError("SOFTWARE_TERMS_VERSION not found in bundle/panel/terms.ts")
    common_match = _COMMON_LIT_RE.search(ts_src)
    if common_match is None:
        raise ValueError("RAW_COMMON_TERMS not found in bundle/panel/terms.ts")
    agents_match = _AGENTS_LIT_RE.search(ts_src)
    if agents_match is None:
        raise ValueError("RAW_AGENTS_TERMS not found in bundle/panel/terms.ts")
    return (
        ver_match.group(1),
        unescape_ts_template_literal(common_match.group(1)),
        unescape_ts_template_literal(agents_match.group(1)),
    )


def resolve_docs_dir(repo_root: Path, explicit: Path | None) -> Path | None:
    if explicit is not None:
        if (explicit / "common-terms.md").is_file() and (explicit / "agents-terms.md").is_file():
            return explicit
        return None
    candidates: list[Path] = []
    for env_key in ("GEOMETER_LEGAL_TERMS_DIR", "GEOMETER_LEGAL_DOCS_DIR"):
        env_dir = os.environ.get(env_key, "").strip()
        if env_dir:
            candidates.append(Path(env_dir))
    candidates.extend(
        [
            repo_root.parent / "docs" / "legal" / "terms",
            repo_root / "docs" / "legal" / "terms",
        ]
    )
    for cand in candidates:
        if (cand / "common-terms.md").is_file() and (cand / "agents-terms.md").is_file():
            return cand
    return None


def validate_finalized_text(version: str, combined: str, label: str) -> str | None:
    if "[" in combined or "]" in combined:
        return f"unstripped '[' or ']' bracket notes found in {label}"
    if not version.lower().startswith("draft"):
        lower = combined.lower()
        if "pending legal review" in lower or "draft — pending" in lower:
            return f"finalized terms ({version}) must not contain draft/pending-review text in {label}"
    return None


def main(argv: list[str] | None = None) -> int:
    repo_root = Path(__file__).resolve().parent.parent
    terms_ts_path = repo_root / "bundle" / "panel" / "terms.ts"

    parser = argparse.ArgumentParser(
        description="Sync or check combined Geometer Software + Agents terms in bundle/panel/terms.ts."
    )
    parser.add_argument(
        "--docs-dir",
        type=Path,
        default=None,
        help="Directory containing common-terms.md and agents-terms.md",
    )
    parser.add_argument(
        "--check",
        action="store_true",
        help="Verify byte-for-byte & SHA-256 parity without modifying files",
    )
    args = parser.parse_args(argv)

    if not terms_ts_path.is_file():
        print(f"sync-terms: missing target {terms_ts_path.relative_to(repo_root)}", file=sys.stderr)
        return 1

    ts_src = terms_ts_path.read_text(encoding="utf-8")
    try:
        version, embedded_common, embedded_agents = extract_embedded_terms(ts_src)
    except ValueError as exc:
        print(f"sync-terms: parse {terms_ts_path.relative_to(repo_root)}: {exc}", file=sys.stderr)
        return 1

    docs_dir = resolve_docs_dir(repo_root, args.docs_dir)
    if docs_dir is None:
        if args.check and os.environ.get("GEOMETER_ALLOW_MISSING_LEGAL_DOCS") == "1":
            embedded_combined = render_combined_terms(
                strip_bracket_notes(embedded_common),
                strip_bracket_notes(embedded_agents),
            )
            err = validate_finalized_text(version, embedded_combined, str(terms_ts_path.relative_to(repo_root)))
            if err:
                print(f"sync-terms: {err}", file=sys.stderr)
                return 1
            print(
                f"sync-terms: WARNING docs/legal/terms absent (GEOMETER_ALLOW_MISSING_LEGAL_DOCS=1); "
                f"embedded terms validated (version={version}, sha256={sha256_hex(embedded_combined)})"
            )
            return 0
        print(
            "sync-terms: canonical docs/legal/terms source files (common-terms.md, agents-terms.md) not found. "
            "Run from the monorepo checkout or set GEOMETER_ALLOW_MISSING_LEGAL_DOCS=1 explicitly to opt out.",
            file=sys.stderr,
        )
        return 2

    common_md = (docs_dir / "common-terms.md").read_text(encoding="utf-8")
    agents_md = (docs_dir / "agents-terms.md").read_text(encoding="utf-8")
    common_clean = strip_bracket_notes(common_md)
    agents_clean = strip_bracket_notes(agents_md)
    combined = render_combined_terms(common_clean, agents_clean)

    err = validate_finalized_text(version, combined, str(docs_dir))
    if err:
        print(f"sync-terms: {err}", file=sys.stderr)
        return 1

    digest = sha256_hex(combined)
    try:
        expected_ts_src = update_terms_ts_source(ts_src, common_clean, agents_clean)
    except ValueError as exc:
        print(f"sync-terms: {exc}", file=sys.stderr)
        return 1

    if args.check:
        if (
            embedded_common != common_clean
            or embedded_agents != agents_clean
            or ts_src != expected_ts_src
        ):
            print(
                f"sync-terms: DRIFT DETECTED in {terms_ts_path.relative_to(repo_root)} "
                f"(expected sha256={digest}). Run `python3 scripts/sync-terms.py` to update.",
                file=sys.stderr,
            )
            return 1
        print(f"sync-terms: OK (byte-identical, version={version}, sha256={digest})")
        return 0

    terms_ts_path.write_text(expected_ts_src, encoding="utf-8")
    print(
        f"sync-terms: updated {terms_ts_path.relative_to(repo_root)} "
        f"(version={version}, bytes={len(combined.encode('utf-8'))}, sha256={digest})"
    )
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
