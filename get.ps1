#requires -Version 5.1
# Standalone installer for an immutable Orion source snapshot.
[CmdletBinding(DefaultParameterSetName='Chat')]
param(
    [Parameter(ParameterSetName='Check')][switch]$Check,
    [Parameter(ParameterSetName='Free')][switch]$Free,
    [Parameter(ParameterSetName='Ollama')][switch]$Ollama,
    [switch]$Web
)
Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'
$ProgressPreference = 'SilentlyContinue'
if ([Environment]::OSVersion.Platform -ne [PlatformID]::Win32NT) { throw 'Use get.sh on Linux.' }
$rev = 'bd3512ac9fdf9f54ac72ee6b805c2cd12b313aa9'
$digest = 'd591608e05ab229bfa4289f2ca74027d41403fe4fdba95f25d733ca4433d5fbe'
$root = Join-Path $env:LOCALAPPDATA 'OrionStart'
$release = Join-Path $root $rev
$entry = Join-Path $release 'start.ps1'
if (!(Test-Path -LiteralPath $entry -PathType Leaf)) {
    $work = Join-Path $root ([guid]::NewGuid().ToString('N'))
    [IO.Directory]::CreateDirectory($work) | Out-Null
    try {
        Write-Host "Downloading Orion $rev..."
        $archive = Join-Path $work 'source.zip'
        Invoke-WebRequest -UseBasicParsing -TimeoutSec 240 -Uri "https://codeload.github.com/irfanpc420/orion-agent/zip/$rev" -OutFile $archive
        if ((Get-FileHash -Algorithm SHA256 -LiteralPath $archive).Hash -ne $digest) {
            throw 'Orion checksum mismatch. No source was executed.'
        }
        Add-Type -AssemblyName System.IO.Compression.FileSystem
        [IO.Compression.ZipFile]::ExtractToDirectory($archive, $work)
        [IO.Directory]::Move((Join-Path $work "orion-agent-$rev"), $release)
    } finally {
        Remove-Item -Force -Recurse -LiteralPath $work -ErrorAction SilentlyContinue
    }
}
$quoted = $entry.Replace("'", "''")
Write-Host "Orion source revision $rev"
Write-Host "Next launch without a download: & '$quoted'"
& $entry @PSBoundParameters
