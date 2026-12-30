#!/usr/bin/env bash
# Run all or followup at the module root.
set -euo pipefail
test -f go.mod && test -d internal/core || { echo "Run from the Orion module root" >&2; exit 2; }
mode=${1:-all}
case "$mode" in all|followup) ;; *) echo 'Expected all or followup' >&2; exit 2 ;; esac
dir="$(cd "$(dirname "$0")" && pwd)"
tmp="$(mktemp -d)"
trap 'rm -f "$tmp/overlay.json" "$tmp/names" "$tmp/packages"; rmdir "$tmp"' EXIT
python3 - "$dir" "$tmp" "$mode" <<'PY'
import json
from pathlib import Path
import re
import sys

source, output, mode = Path(sys.argv[1]), Path(sys.argv[2]), sys.argv[3]
roots = [source]
if mode == "followup":
    roots = [source / "followup"]
overlay, packages, names = {}, set(), []
for root in roots:
    for file in sorted(root.glob("*.go.txt")):
        key = file.name.split(".")[0]
        content = file.read_text(encoding="utf-8")
        tests = re.findall(r"^func (TestAudit\w+)\(", content, re.M)
        pkg = re.search(r"^package (\w+)$", content, re.M).group(1)
        prefix = "followup_" if root != source else ""
        target = Path.cwd() / "internal" / pkg / f"stability_{prefix}{key}_test.go"
        if target.exists() or str(target) in overlay:
            sys.exit(f"Overlay path collision: {target}")
        overlay[str(target)] = str(file)
        packages.add("./internal/" + pkg)
        names.extend(tests)

expected = {"all": 21, "followup": 11}[mode]
if len(names) != expected or len(set(names)) != expected:
    sys.exit(f"{mode}: expected {expected} unique probes, found {names}")
(output / "overlay.json").write_text(json.dumps({"Replace": overlay}))
(output / "names").write_text("^(" + "|".join(names) + ")$")
(output / "packages").write_text("\n".join(sorted(packages)) + "\n")
PY
mapfile -t packages < "$tmp/packages"
go test -overlay="$tmp/overlay.json" -count=1 -timeout 3m -run "$(cat "$tmp/names")" -v "${packages[@]}"
