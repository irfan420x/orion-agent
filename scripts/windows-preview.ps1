# Run from any directory with PowerShell and the Go toolchain in go.mod.
[CmdletBinding()]
param(
    [string]$OutputDirectory = (Join-Path $PSScriptRoot '..\bin\windows-amd64'),
    [switch]$QuickStart
)

Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'
if ([Environment]::OSVersion.Platform -ne [PlatformID]::Win32NT) {
    throw 'Run this native smoke test on Windows.'
}

function Invoke-OrionGo {
    & go @args
    if ($LASTEXITCODE -ne 0) { throw "go $args exited with $LASTEXITCODE" }
}

$destination = [IO.Path]::GetFullPath($OutputDirectory)
$settings = @{ GOOS = 'windows'; GOARCH = 'amd64'; CGO_ENABLED = '0'; GOFLAGS = ''; GOWORK = 'off'; GOTOOLCHAIN = 'local' }
$previous = @{}
Push-Location (Join-Path $PSScriptRoot '..')
try {
    foreach ($key in $settings.Keys) {
        $previous[$key] = [Environment]::GetEnvironmentVariable($key, 'Process')
        [Environment]::SetEnvironmentVariable($key, $settings[$key], 'Process')
    }
    Invoke-OrionGo version
    if (-not $QuickStart) {
        Invoke-OrionGo vet ./internal/filelock ./internal/launchargs ./internal/winhost
        Invoke-OrionGo test -count=1 -timeout 3m ./internal/filelock ./internal/launchargs ./internal/winhost
    }
    [IO.Directory]::CreateDirectory($destination) | Out-Null
    $vcs = if (Test-Path -LiteralPath '.git') { 'auto' } else { 'false' }
    foreach ($tool in 'orion', 'oriond') {
        $binary = Join-Path $destination "$tool.exe"
        Invoke-OrionGo build "-buildvcs=$vcs" -trimpath -ldflags '-s -w' -o $binary "./cmd/$tool"
        & $binary version
        if ($LASTEXITCODE -ne 0) { throw "$tool version failed" }
        $report = & $binary doctor
        if ($LASTEXITCODE -ne 0 -or ($report -join "`n") -notmatch 'Offline calculator: 42') {
            throw "$tool did not pass the offline check"
        }
        $report
    }
    $cli = Join-Path $destination 'orion.exe'
    $menu = & $cli tools
    if ($LASTEXITCODE -ne 0 -or 'calculator' -notin $menu -or 'datetime' -notin $menu -or
        ($menu -match 'shell_exec|code_exec|input|launch|screenshot|browser|file_write|mcp__')) {
        throw 'Unexpected tool registration'
    }
    $hashes = foreach ($name in 'orion.exe','oriond.exe') {
        $digest = Get-FileHash -Algorithm SHA256 -LiteralPath (Join-Path $destination $name)
        '{0}  {1}' -f $digest.Hash.ToLowerInvariant(), $name
    }
    Set-Content -LiteralPath (Join-Path $destination 'SHA256SUMS') -Value $hashes -Encoding Ascii
} finally {
    foreach ($key in $previous.Keys) {
        [Environment]::SetEnvironmentVariable($key, $previous[$key], 'Process')
    }
    Pop-Location
}
