#!/usr/bin/env python3
"""Freeze/check the contract column of a parity matrix.

Rows are Markdown table lines whose first cell starts with --id-prefix.
The contract column is zero-based (default 2: ID, behaviour, contract).

Usage:
    python check-matrix-frozen.py --matrix docs/design/ALIGNMENT-MATRIX.md --freeze
    python check-matrix-frozen.py --matrix docs/design/ALIGNMENT-MATRIX.md
    python check-matrix-frozen.py --self-test

Why: if the contract column can drift during implementation, a GAP can be
silently "aligned" by rewriting the contract. The hash makes that mechanical.
Real source corrections go through the errata table and a re-freeze.
"""

from __future__ import annotations

import argparse
import hashlib
import re
import sys
from datetime import datetime
from pathlib import Path

MARKER = re.compile(
    r"<!--\s*CONTRACT-FROZEN\s+sha256=([0-9a-fA-F]{64})(?:\s+at\s+([^>]*?))?\s*-->"
)
CELL_SPLIT = re.compile(r"(?<!\\)\|")


def parse_rows(text: str, prefix: str, column: int) -> list[tuple[str, str]]:
    rows: list[tuple[str, str]] = []
    for line in text.splitlines():
        stripped = line.strip()
        if not stripped.startswith("|"):
            continue
        cells = [cell.strip() for cell in CELL_SPLIT.split(stripped.strip("|"))]
        if len(cells) <= column:
            continue
        row_id = cells[0].strip().strip("`").strip()
        if not row_id.startswith(prefix):
            continue
        rows.append((row_id, cells[column]))
    return rows


def digest(rows: list[tuple[str, str]]) -> str:
    hasher = hashlib.sha256()
    for row_id, contract in rows:
        hasher.update(row_id.encode("utf-8"))
        hasher.update(b"\0")
        hasher.update(contract.encode("utf-8"))
        hasher.update(b"\n")
    return hasher.hexdigest()


def self_test() -> int:
    sample = "| M-001 | behaviour | contract A | target | test | TODO | evidence |\n"
    rows = parse_rows(sample, "M-", 2)
    if len(rows) != 1:
        print("  x self-test: row was not parsed", file=sys.stderr)
        return 1
    baseline = digest(rows)
    failures = 0

    if digest(parse_rows(sample, "M-", 2)) != baseline:
        print("  x self-test: stable input produced a different hash", file=sys.stderr)
        failures += 1

    drifted = sample.replace("contract A", "contract B")
    if digest(parse_rows(drifted, "M-", 2)) == baseline:
        print("  x self-test: contract drift was not detected", file=sys.stderr)
        failures += 1

    target_only = sample.replace("| target |", "| target-2 |")
    if digest(parse_rows(target_only, "M-", 2)) != baseline:
        print("  x self-test: target-only edit was reported as drift", file=sys.stderr)
        failures += 1

    if failures == 0:
        print("self-test: contract drift is red; target edits are not")
    return 1 if failures else 0


def freeze_text(text: str, digest_value: str, at: str) -> str:
    marker = f"<!-- CONTRACT-FROZEN sha256={digest_value} at {at} -->"
    match = MARKER.search(text)
    if match:
        return text[: match.start()] + marker + text[match.end() :]
    return marker + "\n\n" + text


def main(argv: list[str]) -> int:
    parser = argparse.ArgumentParser(description="Freeze/check a parity matrix contract column")
    parser.add_argument("--matrix", type=Path, help="Markdown matrix file")
    parser.add_argument("--id-prefix", default="M-", help="Row ID prefix (default: M-)")
    parser.add_argument("--contract-column", type=int, default=2, help="Zero-based column (default: 2)")
    parser.add_argument("--freeze", action="store_true", help="Write/update the frozen hash")
    parser.add_argument("--at", default=None, help="Freeze timestamp text (default: now)")
    parser.add_argument("--self-test", action="store_true", help="Run negative-case self-test")
    args = parser.parse_args(argv)

    if args.self_test:
        return self_test()
    if args.matrix is None:
        parser.error("--matrix is required unless --self-test is used")
    if args.contract_column < 0:
        parser.error("--contract-column must be >= 0")
    if not args.matrix.is_file():
        print(f"matrix not found: {args.matrix}", file=sys.stderr)
        return 2

    text = args.matrix.read_text(encoding="utf-8")
    rows = parse_rows(text, args.id_prefix, args.contract_column)
    if not rows:
        print(
            f"no rows with prefix {args.id_prefix!r} in column {args.contract_column}; build the ledger first",
            file=sys.stderr,
        )
        return 2

    actual = digest(rows)
    if args.freeze:
        at = args.at or datetime.now().strftime("%Y-%m-%d %H:%M")
        args.matrix.write_text(freeze_text(text, actual, at), encoding="utf-8", newline="\n")
        print(f"frozen {len(rows)} contracts: sha256={actual}")
        return 0

    match = MARKER.search(text)
    if not match:
        print(
            "missing marker: <!-- CONTRACT-FROZEN sha256=<64hex> at <text> -->",
            file=sys.stderr,
        )
        return 2
    frozen = match.group(1).lower()
    if set(frozen) == {"0"}:
        print(f"not frozen yet ({len(rows)} contracts); review, then run --freeze")
        return 0
    if frozen != actual:
        print("contract column changed: frozen hash does not match", file=sys.stderr)
        print(f"  frozen = {frozen}", file=sys.stderr)
        print(f"  actual = {actual}", file=sys.stderr)
        print("if the source was wrong: add an errata row, then re-freeze", file=sys.stderr)
        return 1
    print(f"contract stable ({len(rows)} rows, sha256={actual})")
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
