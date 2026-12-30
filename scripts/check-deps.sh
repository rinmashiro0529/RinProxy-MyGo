#!/usr/bin/env bash
set -euo pipefail

SCRIPT_DIR="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" >/dev/null 2>&1 && pwd)"
REPO_ROOT="$(cd -- "$SCRIPT_DIR/.." >/dev/null 2>&1 && pwd)"

if command -v python3 >/dev/null 2>&1; then
    PYTHON_BIN=python3
elif command -v python >/dev/null 2>&1; then
    PYTHON_BIN=python
else
    echo "[ERROR] python3 (or python) is required to parse go list JSON output" >&2
    exit 2
fi

"$PYTHON_BIN" - "$REPO_ROOT" "$@" <<'PY'
import argparse
from collections import deque
import json
import os
from pathlib import Path
import re
import shutil
import subprocess
import sys

repo_root = Path(sys.argv[1])
parser = argparse.ArgumentParser(description="Check internal/core dependency boundaries with go list.")
parser.add_argument("--all-targets", action="store_true", help="check windows/amd64, darwin/arm64, and linux/amd64")
parser.add_argument("--strict", action="store_true", help="treat missing go.mod or internal/core as an error")
parser.add_argument("--target", "--targets", dest="targets", action="append", default=[], help="GOOS/GOARCH target; repeat or separate with commas")
parser.add_argument("positional_targets", nargs="*", help=argparse.SUPPRESS)
args = parser.parse_args(sys.argv[2:])

ALL_TARGETS = ["windows/amd64", "darwin/arm64", "linux/amd64"]


def split_targets(values):
    result = []
    seen = set()
    for value in values:
        if value is None:
            continue
        for part in re.split(r"[,;\s]+", str(value)):
            if part and part not in seen:
                seen.add(part)
                result.append(part)
    return result


def run_go(arguments, target=None):
    env = os.environ.copy()
    if target is not None:
        goos, goarch = target.split("/", 1)
        env["GOOS"] = goos
        env["GOARCH"] = goarch
    return subprocess.run(
        ["go", *arguments],
        cwd=str(repo_root),
        env=env,
        text=True,
        encoding="utf-8",
        errors="replace",
        stdout=subprocess.PIPE,
        stderr=subprocess.PIPE,
        check=False,
    )


def parse_json_stream(text):
    decoder = json.JSONDecoder()
    documents = []
    index = 0
    while True:
        while index < len(text) and text[index].isspace():
            index += 1
        if index >= len(text):
            break
        document, end = decoder.raw_decode(text, index)
        documents.append(document)
        index = end
    return documents


def package_dependencies(package):
    result = []
    seen = set()
    for field in ("Imports", "TestImports"):
        values = package.get(field) or []
        if not isinstance(values, list):
            values = [values]
        for dependency in values:
            dependency = str(dependency)
            if dependency and dependency not in seen:
                seen.add(dependency)
                result.append(dependency)
    return result


def forbidden_core_reason(import_path):
    if import_path == "github.com/egoist/mygo" or import_path.startswith("github.com/egoist/mygo/"):
        return "MyGo host framework must not be imported by Core"
    if re.search(r"(^|/)cmd(/|$)", import_path):
        return "cmd composition-root packages must not be imported by Core"
    if re.search(r"(^|/)internal/bridge(/|$)", import_path):
        return "internal/bridge must not be imported by Core"
    if re.search(r"(^|/)internal/platform(/|$)", import_path):
        return "internal/platform must not be imported by Core"
    if import_path == "golang.org/x/sys" or import_path.startswith("golang.org/x/sys/"):
        return "golang.org/x/sys is reserved for platform adapters"
    if re.search(r"(^|/)hosts(/|$)", import_path):
        return "OS-private host modules must not be imported by Core"
    if re.search(r"(^|/)third_party(/|$)", import_path):
        return "third_party host patch modules must not be imported by Core"
    return None


def forbidden_domain_reason(import_path):
    if import_path == "net" or re.match(r"^net/(http|rpc|smtp)(/|$)", import_path):
        return "network implementation package"
    if import_path == "database/sql" or import_path.startswith("database/sql/"):
        return "database implementation package"
    if import_path == "modernc.org/sqlite" or import_path.startswith("modernc.org/sqlite/"):
        return "SQLite implementation package"
    if import_path == "os" or import_path.startswith("os/"):
        return "operating-system I/O package"
    if import_path == "io" or import_path.startswith("io/"):
        return "I/O package"
    if import_path == "bufio":
        return "buffered I/O package"
    return None


def find_forbidden_reachable(package_map, roots, mode):
    found = {}
    visited = set()
    parent = {}
    queue = deque()

    for root in roots:
        if root and root not in visited:
            visited.add(root)
            queue.append(root)

    while queue:
        current = queue.popleft()
        package = package_map.get(current)
        if package is None:
            continue
        for dependency in package_dependencies(package):
            if dependency not in visited:
                visited.add(dependency)
                parent[dependency] = current
                if dependency in package_map:
                    queue.append(dependency)

            if mode == "Core":
                reason = forbidden_core_reason(dependency)
            else:
                reason = forbidden_domain_reason(dependency)
            if reason is None or dependency in found:
                continue

            chain = []
            cursor = dependency
            guard = 0
            while guard < 200:
                chain.insert(0, cursor)
                if cursor not in parent:
                    break
                cursor = parent[cursor]
                guard += 1
            found[dependency] = {
                "dependency": dependency,
                "reason": reason,
                "chain": " -> ".join(chain),
            }

    return list(found.values())


go_mod = repo_root / "go.mod"
core_dir = repo_root / "internal" / "core"
if not go_mod.is_file() or not core_dir.is_dir():
    print("[SKIP] go.mod or internal/core does not exist yet; dependency gate is not applicable.")
    if args.strict:
        print("[FAIL] strict mode requires go.mod and internal/core to exist.")
        sys.exit(2)
    sys.exit(0)

if shutil.which("go") is None:
    print("[ERROR] Go toolchain was not found on PATH; cannot run go list.")
    sys.exit(2)

if args.all_targets:
    targets = list(ALL_TARGETS)
elif args.targets:
    targets = split_targets(args.targets)
elif args.positional_targets:
    targets = split_targets(args.positional_targets)
elif os.environ.get("CHECK_DEPS_TARGETS"):
    targets = split_targets([os.environ["CHECK_DEPS_TARGETS"]])
elif os.environ.get("GOOS") and os.environ.get("GOARCH"):
    targets = [os.environ["GOOS"] + "/" + os.environ["GOARCH"]]
else:
    try:
        go_env = run_go(["env", "GOOS", "GOARCH"])
    except OSError as exc:
        print(f"[ERROR] failed to run 'go env GOOS GOARCH': {exc}")
        sys.exit(2)
    if go_env.returncode != 0:
        print(f"[ERROR] 'go env GOOS GOARCH' exited {go_env.returncode}: {go_env.stderr.strip()}")
        sys.exit(2)
    env_lines = [line.strip() for line in go_env.stdout.splitlines() if line.strip()]
    if len(env_lines) < 2:
        print(f"[ERROR] unable to determine current GOOS/GOARCH from go env output: {go_env.stdout.strip()}")
        sys.exit(2)
    targets = [env_lines[0] + "/" + env_lines[1]]

if not targets:
    print("[ERROR] no GOOS/GOARCH target was selected.")
    sys.exit(2)
for target in targets:
    if re.fullmatch(r"[^/\s]+/[^/\s]+", target) is None:
        print(f"[ERROR] invalid GOOS/GOARCH target {target!r}; expected form 'goos/goarch'.")
        sys.exit(2)

try:
    module_result = run_go(["list", "-m"])
except OSError as exc:
    print(f"[ERROR] failed to run 'go list -m': {exc}")
    sys.exit(2)
if module_result.returncode != 0:
    print(f"[ERROR] 'go list -m' exited {module_result.returncode}: {module_result.stderr.strip()}")
    sys.exit(2)
module_lines = [line.strip() for line in module_result.stdout.splitlines() if line.strip()]
if not module_lines:
    print("[ERROR] unable to determine Go module path from 'go list -m'.")
    sys.exit(2)
module_path = module_lines[0]
core_prefix = module_path + "/internal/core"
domain_prefix = module_path + "/internal/core/domain"

violations = []
violation_keys = set()
target_errors = []
target_error_keys = set()


def add_violation(target, key, message):
    compound = (target, key)
    if compound not in violation_keys:
        violation_keys.add(compound)
        violations.append(f"[{target}] {message}")


def add_target_error(target, message):
    compound = (target, message)
    if compound not in target_error_keys:
        target_error_keys.add(compound)
        target_errors.append(f"[{target}] {message}")


for target in targets:
    print(f"[INFO] checking ./internal/core/... for {target}")
    try:
        list_result = run_go(["list", "-deps", "-json", "./internal/core/..."], target=target)
    except OSError as exc:
        add_target_error(target, f"failed to run go list: {exc}")
        continue
    if list_result.returncode != 0:
        add_target_error(target, f"go list exited {list_result.returncode}: {list_result.stderr.strip()}")
        continue

    try:
        packages = parse_json_stream(list_result.stdout)
    except Exception as exc:
        add_target_error(target, f"failed to parse go list JSON stream: {exc}")
        continue
    if not packages:
        add_target_error(target, "go list returned no packages for ./internal/core/...")
        continue

    package_map = {}
    for package in packages:
        import_path = str(package.get("ImportPath") or "")
        if import_path and import_path not in package_map:
            package_map[import_path] = package

    core_package_paths = sorted(
        path for path in package_map if path == core_prefix or path.startswith(core_prefix + "/")
    )
    if not core_package_paths:
        add_target_error(target, f"no packages matched module prefix {core_prefix!r}")
        continue

    image_imports = {'golang.org/x/image/draw', 'golang.org/x/image/webp', 'golang.org/x/image/bmp'}
    for root in core_package_paths:
        for dep in package_dependencies(package_map[root]):
            if dep.startswith('golang.org/x/image/') and dep not in image_imports:
                add_violation(target, f'image:{root}:{dep}', f'unapproved image dependency {root} -> {dep}')
    for finding in find_forbidden_reachable(package_map, core_package_paths, "Core"):
        add_violation(
            target,
            "core:" + finding["dependency"],
            f"internal/core reaches forbidden dependency {finding['dependency']!r} "
            f"({finding['reason']}); chain: {finding['chain']}",
        )

    domain_package_paths = [
        path for path in core_package_paths if path == domain_prefix or path.startswith(domain_prefix + "/")
    ]
    if not domain_package_paths:
        print(f"[INFO] no internal/core/domain packages found for {target}; domain I/O check not applicable yet")
    else:
        for domain_package_path in domain_package_paths:
            domain_package = package_map[domain_package_path]
            for field in ("Imports", "TestImports"):
                values = domain_package.get(field) or []
                if not isinstance(values, list):
                    values = [values]
                for dependency in values:
                    dependency = str(dependency)
                    reason = forbidden_domain_reason(dependency)
                    if reason is not None:
                        add_violation(
                            target,
                            f"domain:{domain_package_path}:{dependency}",
                            f"internal/core/domain package {domain_package_path!r} directly imports forbidden "
                            f"I/O, network, or database dependency {dependency!r} via {field} ({reason})",
                        )

for violation in violations:
    print(f"[FAIL] {violation}")
for target_error in target_errors:
    print(f"[ERROR] {target_error}")

if target_errors:
    print(f"[ERROR] dependency gate could not complete for {len(target_errors)} target error(s)")
    sys.exit(2)
if violations:
    print(f"[FAIL] dependency gate found {len(violations)} violation(s)")
    sys.exit(1)

print(f"[OK] dependency gate passed for {len(targets)} target(s): {', '.join(targets)}")
sys.exit(0)
PY
