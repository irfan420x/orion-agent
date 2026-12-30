#requires -Version 5.1
[CmdletBinding(DefaultParameterSetName='Chat')]
param(
    [Parameter(ParameterSetName='Check')][switch]$Check,
    [Parameter(ParameterSetName='Free')][switch]$Free,
    [Parameter(ParameterSetName='Ollama')][switch]$Ollama,
    [switch]$Web
)

Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'
if ([Environment]::OSVersion.Platform -ne [PlatformID]::Win32NT -or
    ($env:PROCESSOR_ARCHITECTURE -ne 'AMD64' -and $env:PROCESSOR_ARCHITEW6432 -ne 'AMD64')) {
    throw 'The Windows preview requires Windows x64.'
}

function Resolve-OrionGo {
    $version = '1.27.5'
    $digest = 'd32fac0b088b92c35df5c230fd5e8a71f3b68c5196c5c53dd349cbcb989e1847'
    if (!(Select-String -LiteralPath (Join-Path $PSScriptRoot 'go.mod') -Pattern '^go 1\.27\.5$' -Quiet)) {
        throw 'go.mod has changed. Update the launcher and Go checksum.'
    }
    $go = Get-Command go.exe -CommandType Application -ErrorAction SilentlyContinue | Select-Object -First 1
    if ($go) {
        $report = & $go.Source version
        if ($LASTEXITCODE -eq 0 -and $report -match '^go version go(\d+\.\d+\.\d+) windows/amd64$' -and
            [version]$Matches[1] -ge [version]$version) { return $go.Source }
    }
    $tools = Join-Path $env:LOCALAPPDATA 'OrionStart\tools'
    $dest = Join-Path $tools "go$version-windows-amd64"
    $exe = Join-Path $dest 'bin\go.exe'
    if (!(Test-Path -LiteralPath $exe -PathType Leaf)) {
        Write-Host "Installing verified Go $version for this user..."
        $stage = Join-Path $tools ([guid]::NewGuid().ToString('N'))
        [IO.Directory]::CreateDirectory($stage) | Out-Null
        try {
            $archive = Join-Path $stage 'go.zip'
            Invoke-WebRequest -UseBasicParsing -TimeoutSec 600 -Uri "https://go.dev/dl/go$version.windows-amd64.zip" -OutFile $archive
            if ((Get-FileHash -Algorithm SHA256 -LiteralPath $archive).Hash -ne $digest) {
                throw 'Go checksum mismatch. Nothing has been extracted.'
            }
            Add-Type -AssemblyName System.IO.Compression.FileSystem
            [IO.Compression.ZipFile]::ExtractToDirectory($archive, $stage)
            [IO.Directory]::Move((Join-Path $stage 'go'), $dest)
        } finally {
            Remove-Item -Force -Recurse -LiteralPath $stage -ErrorAction SilentlyContinue
        }
    }
    $report = & $exe version
    if ($LASTEXITCODE -ne 0 -or $report -ne "go version go$version windows/amd64") {
        throw 'Private Go toolchain failed verification.'
    }
    return $exe
}

function Read-OrionKey {
    if ([Console]::IsInputRedirected) { throw 'Set ORION_API_KEY or use an interactive console.' }
    $key = Read-Host 'OpenRouter key (hidden, this session only)' -AsSecureString
    try {
        $plain = [Net.NetworkCredential]::new('', $key).Password
        if ([string]::IsNullOrWhiteSpace($plain)) { throw 'No API key provided.' }
        $env:ORION_API_KEY = $plain
    } finally {
        $key.Dispose()
    }
}

$previous = @{}
$ProgressPreference = 'SilentlyContinue'
foreach ($name in 'PATH','GOROOT','GOENV','GOFLAGS','GOWORK','GOTOOLCHAIN','GOEXPERIMENT','GOAMD64',
    'ORION_PROVIDER','ORION_MODEL','ORION_FREE_POOL','ORION_API_KEY','ORION_TELEGRAM_TOKEN') {
    $previous[$name] = [Environment]::GetEnvironmentVariable($name, 'Process')
}
try {
    $env:GOENV = 'off'
    $env:GOWORK = 'off'
    $env:GOTOOLCHAIN = 'local'
    $env:GOFLAGS = $null
    $env:GOROOT = $null
    $env:GOEXPERIMENT = $null
    $env:GOAMD64 = $null
    $env:ORION_API_KEY = $null
    $env:ORION_TELEGRAM_TOKEN = $null
    $compiler = Resolve-OrionGo
    $env:PATH = (Split-Path -Parent $compiler) + ';' + $previous['PATH']
    & (Join-Path $PSScriptRoot 'scripts\windows-preview.ps1') -QuickStart
    $cli = Join-Path $PSScriptRoot 'bin\windows-amd64\orion.exe'
    if ($Check) {
        Write-Host "Offline check passed. CLI at $cli"
        return
    }
    $env:ORION_API_KEY = $previous['ORION_API_KEY']
    if (!$Free -and !$Ollama -and !$env:ORION_PROVIDER) {
        if ($env:ORION_FREE_POOL -eq '1') { $Free = $true }
        else {
            if ([Console]::IsInputRedirected) { throw 'Choose -Free or -Ollama, or configure ORION_PROVIDER.' }
            Write-Host '1  OpenRouter free pool (requires a key)'
            Write-Host '2  Local Ollama (requires a running model)'
            switch (Read-Host 'Choose 1 or 2') {
                '1' { $Free = $true }
                '2' { $Ollama = $true }
                default { throw 'Setup cancelled. No provider was selected.' }
            }
        }
    }
    if ($Free) {
        $env:ORION_PROVIDER = 'openrouter'
        $env:ORION_FREE_POOL = '1'
    } elseif ($Ollama) {
        $env:ORION_PROVIDER = 'ollama'
        $env:ORION_FREE_POOL = '0'
        if (!$env:ORION_MODEL -and ![Console]::IsInputRedirected) {
            $model = Read-Host 'Installed Ollama model [llama3.1]'
            if ($model) { $env:ORION_MODEL = $model }
        }
    }
    if ($env:ORION_FREE_POOL -eq '1') {
        if ($env:ORION_PROVIDER -ne 'openrouter' -or $env:ORION_MODEL) {
            throw 'Free mode requires OpenRouter and no ORION_MODEL.'
        }
        if (!$env:ORION_API_KEY) { Read-OrionKey }
    } elseif ($env:ORION_PROVIDER -in 'ollama','or-free') {
        $env:ORION_API_KEY = $null
        if ($env:ORION_PROVIDER -eq 'ollama') {
            try { Invoke-RestMethod -TimeoutSec 4 -Uri 'http://127.0.0.1:11434/api/tags' | Out-Null }
            catch { throw 'Ollama is unavailable on port 11434. Start it and pull your model, or use -Free.' }
        }
    }
    $chatArgs = @('chat')
    if ($Web) { $chatArgs += '--web' }
    & $cli @chatArgs
    if ($LASTEXITCODE -ne 0) { throw "Orion exited with $LASTEXITCODE." }
} finally {
    foreach ($name in $previous.Keys) {
        [Environment]::SetEnvironmentVariable($name, $previous[$name], 'Process')
    }
}
