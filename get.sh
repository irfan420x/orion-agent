#!/usr/bin/env bash
# Standalone installer for an immutable Orion source snapshot. Keep stdin for chat.
set +x
set -euo pipefail
launch_orion() {
    local rev=bd3512ac9fdf9f54ac72ee6b805c2cd12b313aa9
    local digest=fb73125e33e497e580ab7ab52f6cf4d8bb252200372ef413834c96bb1bad695c
    local root="$HOME/.local/share/orion-start"
    local release="$root/$rev"
    [[ $(uname -s) == Linux && $HOME == /* ]] || { echo 'Use this launcher on Linux with a home directory.' >&2; exit 1; }
    if [[ ! -f "$release/start.sh" ]]; then
        (
            umask 077
            unset ORION_API_KEY ORION_TELEGRAM_TOKEN
            for tool in curl sha256sum tar; do
                command -v "$tool" >/dev/null || { echo "Install $tool and retry." >&2; exit 1; }
            done
            mkdir -p "$root"
            work=$(mktemp -d "$root/.download.XXXXXXXX")
            trap 'rm -rf -- "$work"' EXIT
            echo "Downloading Orion $rev..."
            curl -qfsSL --proto '=https' --proto-redir '=https' --retry 2 --connect-timeout 15 --max-time 240 \
                "https://codeload.github.com/irfanpc420/orion-agent/tar.gz/$rev" -o "$work/source.tar.gz"
            printf '%s  %s\n' "$digest" "$work/source.tar.gz" | sha256sum --check --status ||
                { echo 'Orion checksum mismatch. No source was executed.' >&2; exit 1; }
            tar -xzf "$work/source.tar.gz" -C "$work"
            mv -T -- "$work/orion-agent-$rev" "$release" || [[ -f "$release/start.sh" ]]
        )
    fi
    printf 'Orion source revision %s\n' "$rev"
    printf 'Next launch without a download: bash %q\n' "$release/start.sh"
    exec bash "$release/start.sh" "$@"
}
launch_orion "$@"
