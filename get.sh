#!/usr/bin/env bash
# Standalone installer for an immutable Orion source snapshot. Keep stdin for chat.
set +x
set -euo pipefail
launch_orion() {
    local rev=1ee301df2746fe42fa93b80b865339b6bc09baa3
    local digest=d1333a095c9043960470669923128bf89bfbc85ae97cca45d238a88ff60067fb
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
    printf 'Next launch without a download: bash %q\n' "$release/start.sh"
    exec bash "$release/start.sh" "$@"
}
launch_orion "$@"
