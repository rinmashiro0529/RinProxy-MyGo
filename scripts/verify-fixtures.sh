#!/usr/bin/env bash
set -euo pipefail

SCRIPT_DIR="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" >/dev/null 2>&1 && pwd)"
REPO_ROOT="$(cd -- "$SCRIPT_DIR/.." >/dev/null 2>&1 && pwd)"
FIXTURE_DIR="$REPO_ROOT/testdata/contracts/v1"

if command -v python3 >/dev/null 2>&1; then
    PYTHON_BIN=python3
elif command -v python >/dev/null 2>&1; then
    PYTHON_BIN=python
else
    echo "[ERROR] python3 (or python) is required to parse MANIFEST.json offline" >&2
    exit 2
fi

FIXTURE_DIR="$FIXTURE_DIR" "$PYTHON_BIN" - <<'PY'
import hashlib
import json
import os
from pathlib import Path
import re
import sys

EXPECTED_REPOSITORY = "cpa-quota-baseline/ios-reference"
EXPECTED_COMMIT = "33691651160feefb4df4cd1cd00ac1f507b7f2ee"

fixture_dir = Path(os.environ["FIXTURE_DIR"])
manifest_path = fixture_dir / "MANIFEST.json"
errors = []


def add_error(message):
    errors.append(message)
    print(f"[FAIL] {message}")


if not fixture_dir.is_dir():
    add_error(f"fixture directory is missing: {fixture_dir}")
    sys.exit(1)
if not manifest_path.is_file():
    add_error(f"manifest is missing: {manifest_path}")
    sys.exit(1)

try:
    manifest = json.loads(manifest_path.read_text(encoding="utf-8"))
except Exception as exc:
    add_error(f"manifest is not valid JSON: {exc}")
    sys.exit(1)

if manifest.get("source_repository") != EXPECTED_REPOSITORY:
    add_error(
        "manifest source_repository mismatch: "
        f"expected {EXPECTED_REPOSITORY!r}, got {manifest.get('source_repository')!r}"
    )
if manifest.get("source_commit_sha") != EXPECTED_COMMIT:
    add_error(
        "manifest source_commit_sha mismatch: "
        f"expected {EXPECTED_COMMIT!r}, got {manifest.get('source_commit_sha')!r}"
    )

entries = manifest.get("fixtures")
if not isinstance(entries, list):
    entries = []
if len(entries) != 5:
    add_error(f"manifest must contain exactly 5 fixtures, got {len(entries)}")

expected = {}
for entry in entries:
    if not isinstance(entry, dict):
        add_error("manifest contains a non-object fixture entry")
        continue
    name = entry.get("name")
    if not isinstance(name, str) or not name:
        add_error("manifest contains a fixture with an empty name")
        continue
    if "/" in name or "\\" in name or Path(name).name != name:
        add_error(f"fixture name is not a plain file name: {name!r}")
        continue
    if name in expected:
        add_error(f"manifest contains duplicate fixture name: {name!r}")
        continue

    size = entry.get("size_bytes")
    if not isinstance(size, int) or isinstance(size, bool) or size < 0:
        add_error(f"fixture {name!r} has invalid size_bytes: {size!r}")
        continue

    sha256 = entry.get("sha256")
    if not isinstance(sha256, str) or re.fullmatch(r"[0-9a-f]{64}", sha256) is None:
        add_error(f"fixture {name!r} has invalid lowercase sha256: {sha256!r}")
        continue
    if not entry.get("source_path"):
        add_error(f"fixture {name!r} has an empty source_path")
        continue

    expected[name] = {"size": size, "sha256": sha256}

try:
    actual_entries = list(os.scandir(fixture_dir))
except OSError as exc:
    add_error(f"cannot list fixture directory: {exc}")
    actual_entries = []

for item in actual_entries:
    if item.name == "MANIFEST.json":
        continue
    if item.name not in expected:
        kind = "directory" if item.is_dir(follow_symlinks=False) else "file"
        add_error(f"unexpected extra {kind} in fixture directory: {item.name}")

for name in sorted(expected):
    path = fixture_dir / name
    expected_item = expected[name]
    try:
        is_regular = path.is_file() and not path.is_symlink()
    except OSError:
        is_regular = False
    if not is_regular:
        add_error(f"fixture is missing or is not a regular file: {name}")
        continue

    data = path.read_bytes()
    actual_size = len(data)
    size_matches = actual_size == expected_item["size"]
    if not size_matches:
        add_error(
            f"fixture {name!r} size mismatch: expected {expected_item['size']} bytes, "
            f"got {actual_size} bytes"
        )

    actual_hash = hashlib.sha256(data).hexdigest()
    hash_matches = actual_hash == expected_item["sha256"]
    if not hash_matches:
        add_error(
            f"fixture {name!r} sha256 mismatch: expected {expected_item['sha256']}, "
            f"got {actual_hash}"
        )

    if size_matches and hash_matches:
        print(f"[OK] {name} size={actual_size} sha256={actual_hash}")

if errors:
    print(f"[FAIL] contract fixture verification failed with {len(errors)} error(s)")
    sys.exit(1)

print(f"[OK] all {len(expected)} contract fixtures match MANIFEST.json")
sys.exit(0)
PY
