#!/usr/bin/env bash
# Keep dependencies inside the extracted directory. No root privileges are needed.
set -euo pipefail
umask 077
cd -- "$(dirname -- "$0")"
if (( EUID == 0 )); then
  echo "Start Orion Live as your ordinary desktop user." >&2
  exit 2
fi
if [[ ! -x .venv/bin/python ]]; then
  python3 -m venv .venv || { echo "Install python3-venv, then try again." >&2; exit 1; }
fi
if [[ ! -f .venv/orion-live-ready ]] || [[ requirements.txt -nt .venv/orion-live-ready ]]; then
  .venv/bin/python -m pip install -r requirements.txt
  .venv/bin/python -m playwright install chromium
  touch .venv/orion-live-ready
fi
exec .venv/bin/python -B serve.py "$@"
