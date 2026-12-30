# Start Orion in one command

Use [the Linux or Windows command](../README.md#start-orion-with-one-command) from a regular terminal. The first launch requires internet access. An interactive prompt lets you choose a model. No administrator account, Git, Make or manual Go installation is required.

| System | Required | Tested setup |
| --- | --- | --- |
| Linux | Bash, curl, tar, gzip, coreutils and awk | Ubuntu x64 |
| Windows | x64, PowerShell 5.1 or 7, local script execution permitted | Windows Server 2025 x64 |

The Linux launcher also recognizes arm64 and pins its Go archive. ARM hardware has not been tested. Keep the normal PowerShell policy. If a managed device blocks scripts, use the approved installation channel for that device.

## What happens

1. `get.sh` or `get.ps1` downloads Orion snapshot `1ee301df2746fe42fa93b80b865339b6bc09baa3` into a private staging directory and checks the archive SHA-256 before extraction. The default download uses this fork. Review the bootstrap from a trusted commit before running it. The checksum protects the archive and assumes the bootstrap itself is trusted.
2. `start.sh` or `start.ps1` reuses a compatible local Go compiler. If necessary it downloads Go 1.27.5 from go.dev, checks the pinned SHA-256 and unpacks it under the current account. A cold build can take several minutes.
3. Linux builds the CLI, daemon and static seccomp helper. Windows builds the [native preview](windows.md) and checks both executables with the offline calculator. Only the CLI starts. The launcher leaves login profiles, system PATH, services and existing config files in place.
4. Choose **1** for OpenRouter free routing or **2** for Ollama. Enter a key only at the hidden prompt. The launcher passes it to this session through the environment and does not save it. A hosted provider receives the messages you send. For Ollama, start the local server at port 11434 and select an installed tool-capable model. The launcher does not download model weights.
5. Type a message. Type `/quit` to leave. The printed local command starts the same snapshot again without fetching the bootstrap. Go reuses its build cache.

## Local commands

These also work from any trusted checkout. A checkout builds the files in that directory, including local edits.

| Goal | Linux | Windows PowerShell |
| --- | --- | --- |
| Build and open chat | `bash start.sh` | `.\start.ps1` |
| Check the build without a model | `bash start.sh --check` | `.\start.ps1 -Check` |
| OpenRouter free pool | `bash start.sh --free` | `.\start.ps1 -Free` |
| Local Ollama | `bash start.sh --ollama` | `.\start.ps1 -Ollama` |
| Approve individual web lookups | Normal Linux permissions | `.\start.ps1 -Web` |

The same options work on the downloaded `get` scripts. For example, a saved `get.sh` accepts `bash get.sh --check`. Repeating the web command fetches the bootstrap and reuses the pinned source directory when present.

- Linux reuses `~/.orion/config.json` and the agent's usual data directory. Configured providers can incur charges. Select `--free` explicitly to request free routing. Linux uses the normal permission gate and sandbox defaults. Check the sandbox warning before allowing shell actions. Install bubblewrap through your distribution when required.
- Windows uses the process environment and in-memory history. Shell, desktop, browser automation and Windows services remain outside the preview. Use `-Web` from an interactive console for web search and fetch.
- For unattended setup, supply the provider settings through your environment. For free routing use `ORION_PROVIDER=openrouter`, `ORION_FREE_POOL=1` and a secret-manager-provided `ORION_API_KEY`. Clear `ORION_MODEL`. The Linux session rejects a custom OpenRouter URL or configured fallback providers in this mode. No key belongs in a command, launch script or support log.

## Recovery and updates

Downloaded sources and private tools live in `~/.local/share/orion-start` on Linux or `%LOCALAPPDATA%\OrionStart` on Windows. Treat this per-user cache as trusted executable code. Each snapshot has its own directory. Use the printed path for offline re-entry with an installed local model. If a download fails its checksum, stop and verify the published version. Keep the check enabled. A failed build exits before chat starts.

To remove the downloaded copy, close Orion and remove only the launcher's directory after checking for local edits. Linux conversations and configuration remain in `~/.orion`. A system Go installation, its shared build cache and any separate service installation have their own lifecycles.

When promoting another snapshot, first test the checkout, then pin the same commit in both bootstrap files and this document. Verify fresh GitHub codeload archives for both formats, refresh their SHA-256 values and run the launcher workflow. A changed Go version also requires updated official toolchain checksums. The workflow uses a loopback Ollama fixture and no production credentials.
