#!/usr/bin/env bash
# Build the checkout and start the full Linux CLI. Never run this with sudo.
set +x
set -euo pipefail
die() { printf 'Orion: %s\n' "$*" >&2; exit 1; }
case "${1:-}" in
    --help|-h) echo 'Usage: bash start.sh [--check | --free | --ollama]'; exit 0 ;;
    --check|--free|--ollama|'') mode=${1:-} ;;
    *) die 'Use bash start.sh --help.' ;;
esac
(( $# <= 1 )) || die 'Supply a single option.'
[[ $(uname -s) == Linux ]] || die 'Use start.ps1 on Windows.'
[[ $HOME == /* ]] || die 'HOME must be an absolute path.'
case "$(uname -m)" in
    x86_64) arch=amd64; digest=174b28eaedab04ef98bf14ee72d24122d14f66fcde618c76028b61d9f88fff91 ;;
    aarch64|arm64) arch=arm64; digest=6646f0fca41f88090aef3ebbfc2b93a80b33c329f16f8a140302809eea0ebbdb ;;
    *) die 'This launcher supports Linux x86-64 and arm64.' ;;
esac
src=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd -P)
bin="$src/bin/quick-linux-$arch"
[[ -f $src/go.mod ]] || die 'Use start.sh from the Orion checkout.'
(
    umask 077
    unset ORION_API_KEY ORION_TELEGRAM_TOKEN GOROOT GOOS GOARCH GOEXPERIMENT GOAMD64 GOARM64
    export GOENV=off GOTOOLCHAIN=local GOWORK=off GOFLAGS='' CGO_ENABLED=0
    cd "$src"
    version=1.27.5
    [[ $(awk '$1=="go" {print $2}' go.mod) == "$version" ]] ||
        die 'go.mod has changed. Update the launcher and pinned Go checksums.'
    goversion=$(go version 2>/dev/null || :)
    if [[ ! $goversion =~ ^go\ version\ go1\.([0-9]+)\.([0-9]+)\ linux/$arch$ ]] ||
        (( BASH_REMATCH[1] < 27 || (BASH_REMATCH[1] == 27 && BASH_REMATCH[2] < 5) )); then
        tools="$HOME/.local/share/orion-start/tools"
        dest="$tools/go$version-linux-$arch"
        if [[ ! -x $dest/bin/go ]]; then
            for tool in curl tar sha256sum; do
                command -v "$tool" >/dev/null || die "Install $tool to download Go."
            done
            mkdir -p "$tools"
            work=$(mktemp -d "$tools/.go.XXXXXXXX")
            trap 'rm -rf -- "$work"' EXIT
            echo "Installing verified Go $version for this user..."
            curl -qfsSL --proto '=https' --proto-redir '=https' --retry 2 --connect-timeout 15 --max-time 600 \
                "https://go.dev/dl/go$version.linux-$arch.tar.gz" -o "$work/go.tar.gz"
            printf '%s  %s\n' "$digest" "$work/go.tar.gz" | sha256sum --check --status ||
                die 'Go checksum mismatch. Nothing has been extracted.'
            tar -xzf "$work/go.tar.gz" -C "$work"
            mv -T -- "$work/go" "$dest" || [[ -x $dest/bin/go ]] || die 'Go installation failed.'
        fi
        export PATH="$dest/bin:$PATH"
        [[ $(go version) == "go version go$version linux/$arch" ]] || die 'Private Go toolchain failed verification.'
    fi
    mkdir -p "$bin"
    echo 'Building Orion CLI, daemon and seccomp helper...'
    # A source archive can live below an unrelated or inaccessible .git.
    # Only a checkout of Orion itself may contribute VCS metadata.
    vcs=false
    if [[ -e .git ]]; then vcs=auto; fi
    go build -buildvcs="$vcs" -trimpath -ldflags '-s -w' -o "$bin/" ./cmd/orion ./cmd/oriond
    go build -buildvcs="$vcs" -trimpath -ldflags '-s -w' -o "$bin/orion-seccomp" ./internal/sandbox/cmd/launcher
    for name in orion oriond orion-seccomp; do
        report=$("$bin/$name" version)
        [[ $report == "$name "* ]] || die "Invalid $name build."
        printf '%s\n' "$report"
    done
)
if [[ $mode == --check ]]; then
    printf 'Offline check passed. Binaries in %s\n' "$bin"
    exit 0
fi

# Respect existing installations. On an unconfigured machine ask before
# selecting a provider. Never consume piped prompts as a credential.
if [[ -z $mode && -z ${ORION_PROVIDER:-} && ! -e $HOME/.orion/config.json ]]; then
    if [[ ${ORION_FREE_POOL:-} == 1 ]]; then
        mode=--free
    else
        [[ -t 0 && -t 2 ]] || die 'Choose --free or --ollama, or configure ORION_PROVIDER.'
        printf 'Choose a model provider\n  1  OpenRouter free pool (requires a key)\n  2  Local Ollama (requires a running model)\n' >&2
        read -r -p 'Choose 1 or 2: ' choice || die 'Setup cancelled.'
        case "$choice" in
            1) mode=--free ;;
            2) mode=--ollama ;;
            *) die 'Setup cancelled. No provider was selected.' ;;
        esac
    fi
fi

if [[ $mode == --free ]]; then
    export ORION_PROVIDER=openrouter ORION_FREE_POOL=1
elif [[ $mode == --ollama ]]; then
    export ORION_PROVIDER=ollama ORION_FREE_POOL=0
    unset ORION_API_KEY
    if [[ -z ${ORION_MODEL:-} && -t 0 && -t 2 ]]; then
        read -r -p 'Installed Ollama model [llama3.1]: ' ORION_MODEL || die 'Setup cancelled.'
        export ORION_MODEL=${ORION_MODEL:-llama3.1}
    fi
fi
if [[ ${ORION_FREE_POOL:-} == 1 ]]; then
    [[ ${ORION_PROVIDER:-openrouter} == openrouter && -z ${ORION_MODEL:-} ]] ||
        die 'Free mode requires OpenRouter and no ORION_MODEL.'
    export ORION_PROVIDER=openrouter
    if [[ -z ${ORION_API_KEY:-} ]]; then
        [[ -t 0 && -t 2 ]] || die 'Set ORION_API_KEY in a trusted environment or use an interactive terminal.'
        IFS= read -rs -p 'OpenRouter key (hidden, this session only): ' ORION_API_KEY || die 'Setup cancelled.'
        printf '\n' >&2
        [[ -n $ORION_API_KEY ]] || die 'No API key provided.'
        export ORION_API_KEY
    fi
elif [[ ${ORION_PROVIDER:-} == ollama ]]; then
    unset ORION_API_KEY
    if command -v curl >/dev/null && ! curl -qfsS --noproxy '*' --max-time 4 http://127.0.0.1:11434/api/tags >/dev/null; then
        die 'Ollama is not running on port 11434. Start it and pull your model, or use --free.'
    fi
fi
exec "$bin/orion" chat
