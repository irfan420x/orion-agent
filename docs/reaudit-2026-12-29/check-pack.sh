#!/usr/bin/env bash
# Run at the root of the upgraded module. Use the installed pack or another fixture.
set -euo pipefail
dir="$(cd "$(dirname "$0")" && pwd)"
overlay="$(mktemp --suffix=.json)"
trap 'unlink "$overlay"' EXIT
export ORION_FIXTURE="${ORION_FIXTURE:-$HOME/.orion/skills}"
python3 - "$dir" > "$overlay" <<'PY'
from pathlib import Path
import json
import sys
print(json.dumps({"Replace": {str(Path.cwd() / "internal/core/real_pack_test.go"): str(Path(sys.argv[1]) / "pack.go.txt")}}))
PY
go test -count=1 -v -overlay="$overlay" -run '^TestRealCatalog$' ./internal/core
