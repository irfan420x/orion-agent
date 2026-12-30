# Orion on Windows x64

This native preview runs the existing Go agent loop, provider clients, permission gate and in-memory conversation store. The CLI and JSON Lines worker target Windows 10 and 11 on x64. Keep your Linux installation for the full agent.

## One-command launch

Use [the PowerShell command](../README.md#start-orion-with-one-command) from any directory, or run `.\start.ps1` from this checkout. `.\start.ps1 -Check` needs no provider account. The [launcher guide](one-command.md) explains the local installation, free-pool mode and recovery.

## Build and check

Install the Go version in [go.mod](../go.mod) and open PowerShell at the repository root. The script uses the installed Go toolchain. It runs tests with a local model fixture, builds both programs, checks the tool list, runs the offline calculator and writes SHA-256 checksums.

```powershell
.\scripts\windows-preview.ps1
.\bin\windows-amd64\orion.exe doctor
.\bin\windows-amd64\orion.exe tools
```

No provider account is needed for these checks. A successful doctor command confirms local tool execution only. The binaries are development builds and are unsigned.

To cross-compile from Linux without executing Windows code, run these commands from the repository root.

```sh
mkdir -p bin/windows-amd64
GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build -trimpath -o bin/windows-amd64/ ./cmd/orion ./cmd/oriond
```

Use those two build targets. The Linux service, audit backend, desktop integration, deployment utilities and several of their tests still depend on Unix APIs. Repository-wide Windows builds and tests remain outside the preview.

On Linux, run `go test -tags orionpreview ./internal/winhost` to exercise the preview host against a loopback provider. The Windows runner also checks native locking and child-process handling.

## Chat with a local model

Start Ollama on its normal local port and choose an installed model with tool support. The default is `llama3.1`. A session keeps its history in memory. Type `/reset` to clear it or `/exit` to leave. Use `chat` for private prompts because command arguments can appear in process listings and shell history.

```powershell
$env:ORION_PROVIDER = 'ollama'
$env:ORION_MODEL = 'llama3.1'
.\bin\windows-amd64\orion.exe run 'Calculate (23 + 19) * 2'
.\bin\windows-amd64\orion.exe chat
```

Calculator and date/time are enabled by default. To allow web lookup, use `chat --web` or `run --web` from a console. Only `web_fetch` and `web_search` are added. Check each destination or query before approving with `y`. All other answers deny the request. Redirected input cannot approve network tools. Choosing a remote provider still sends chat messages to that provider.

## OpenRouter free pool

The preview reads settings from the process environment. It does not import the Linux configuration, keys, plugins, hooks or transcripts. Supply `ORION_API_KEY` through a trusted local secret manager. Do not include a key in a prompt, script, command argument or source file.

```powershell
$env:ORION_PROVIDER = 'openrouter'
$env:ORION_FREE_POOL = '1'
Remove-Item Env:ORION_MODEL -ErrorAction SilentlyContinue
.\bin\windows-amd64\orion.exe chat
```

Free-pool mode uses Orion's existing free-model router. It rejects a simultaneous pinned model. For a pinned hosted model select `openrouter`, `openai`, `anthropic` or `deepseek`, set `ORION_FREE_POOL` to `0` and set `ORION_MODEL` explicitly. Hosted models may incur charges. The `or-free` option targets an already running local aggregator. Local clients never receive the hosted provider key.

## Local JSON Lines worker

Start `oriond.exe stdio` as a child process with UTF-8 pipes. Send one object per line. Supply a nonempty string `id` of at most 128 bytes and a nonempty `prompt`. The entire line must fit in 64 KiB. Large lines beyond the scanner limit end the process. Unknown or duplicate fields are rejected. Every request gets a fresh chat history. Requests run in order. Close stdin to exit. Standard output contains JSON replies and standard error carries diagnostics.

```powershell
'{"id":"q1","prompt":"Calculate 19 plus 23"}' | .\bin\windows-amd64\oriond.exe stdio
```

Successful replies contain `id` and `answer`. An error reply contains `id` and `error`. Malformed requests have an empty ID. The worker exposes no listening port or web tools and does not install a Windows service.

## Boundaries

- The Windows registry accepts only the four preview tools. A normal session exposes two. The worker cannot approve a network tool.
- No PowerShell execution, host file tools, Linux sandbox fallback, MCP launch, interactive Chromium, screenshots, input automation, Telegram polling, background jobs or persistent audit log are enabled in this preview.
- Linux process group operations fail before launch on Windows. File locking uses LockFileEx. The shared Linux implementation retains flock and the existing no-follow flags.
- Before broader rollout, test process containment and ACLs separately, then add the Live browser adapter, native desktop interaction and service lifecycle with their own Windows tests. Keep these capabilities disabled until their permission and recovery paths have been verified.
