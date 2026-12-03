#Requires -Version 5.1
[CmdletBinding()]
param(
    [Parameter(Mandatory = $true)]
    [ValidateNotNullOrEmpty()]
    [string]$Output,

    [ValidatePattern('\A(?:latest|v[0-9][a-zA-Z0-9.-]*)\z')]
    [string]$Version = 'latest'
)

$ErrorActionPreference = 'Stop'
$ProgressPreference = 'SilentlyContinue'

if (-not [Runtime.InteropServices.RuntimeInformation]::IsOSPlatform([Runtime.InteropServices.OSPlatform]::Windows)) {
    throw 'Run install.ps1 on Windows. Linux and macOS use install.sh.'
}

$architecture = switch ([Runtime.InteropServices.RuntimeInformation]::OSArchitecture.ToString()) {
    'X64' { 'amd64' }
    'Arm64' { 'arm64' }
    default { throw 'Stack Ship requires Windows x64 or ARM64.' }
}

$releaseRoot = $env:SHIP_STACK_RELEASE_ROOT
if (-not $releaseRoot) {
    $releaseRoot = 'https://github.com/ship-ecosystem/stack-ship/releases'
}
$releaseRoot = $releaseRoot.TrimEnd('/')
$source = if ($Version -eq 'latest') { "$releaseRoot/latest/download" } else { "$releaseRoot/download/$Version" }

function Get-ReleaseAsset($Name, $Destination) {
    $uri = [Uri]::new("$source/$Name", [UriKind]::Absolute)
    if ($uri.IsFile) {
        Copy-Item -LiteralPath $uri.LocalPath -Destination $Destination
    } else {
        Invoke-WebRequest -Uri $uri -OutFile $Destination -UseBasicParsing
    }
}

function Assert-LocalPath($Path, [switch]$Directory) {
    $item = Get-Item -LiteralPath $Path -Force -ErrorAction SilentlyContinue
    if ($null -ne $item -and (($item.Attributes -band [IO.FileAttributes]::ReparsePoint) -or
            $item.PSIsContainer -ne $Directory.IsPresent)) {
        throw "Unexpected file type at $Path."
    }
}

function Move-InstalledFile($From, $To) {
    if ([IO.File]::Exists($To)) {
        [IO.File]::Replace($From, $To, [NullString]::Value)
    } else {
        [IO.File]::Move($From, $To)
    }
}

$id = [Guid]::NewGuid().ToString('N')
$work = Join-Path ([IO.Path]::GetTempPath()) "ship-stack-$id"
[void][IO.Directory]::CreateDirectory($work)
$lockHandle = $null
$staged = $null
$receipt = $null

try {
    $archiveName = "ship-stack_windows_${architecture}.tar.gz"
    $archive = Join-Path $work $archiveName
    $manifest = Join-Path $work 'SHA256SUMS'
    Get-ReleaseAsset 'SHA256SUMS' $manifest
    Get-ReleaseAsset $archiveName $archive

    $checksumPattern = '^([a-f0-9]{64})\s+\*?' + [regex]::Escape($archiveName) + '$'
    $expected = @(foreach ($line in Get-Content -LiteralPath $manifest) {
        if ($line -match $checksumPattern) { $Matches[1] }
    })
    if ($expected.Count -ne 1) { throw "Release manifest has no unique checksum for $archiveName." }
    if ((Get-FileHash -LiteralPath $archive).Hash -ne $expected[0]) { throw 'Archive checksum mismatch.' }

    & tar.exe -xzf $archive -C $work ship.exe
    if ($LASTEXITCODE -ne 0) { throw 'The release archive must contain ship.exe.' }
    $binary = Join-Path $work 'ship.exe'
    Assert-LocalPath $binary
    $requested = (Get-FileHash -LiteralPath $binary).Hash

    $project = $ExecutionContext.SessionState.Path.GetUnresolvedProviderPathFromPSPath($Output)
    $target = Join-Path $project 'ship.exe'
    $state = Join-Path $project '.ship-stack'
    Assert-LocalPath $state -Directory
    [void][IO.Directory]::CreateDirectory($state)

    $lock = Join-Path $state 'install.lock'
    try {
        $lockHandle = [IO.File]::Open($lock, 'CreateNew', 'Write', 'None')
    } catch [IO.IOException] {
        if (Test-Path -LiteralPath $lock) { throw "Another Stack Ship installation is active in $project." }
        throw
    }

    $installed = Join-Path $state 'installed.sha256'
    Assert-LocalPath $installed
    Assert-LocalPath $target
    if ([IO.File]::Exists($target)) {
        $current = (Get-FileHash -LiteralPath $target).Hash
        $managed = if ([IO.File]::Exists($installed)) { [IO.File]::ReadAllText($installed).Trim() }
        if ($current -ne $requested -and $current -ne $managed) {
            throw "$target already exists and belongs to another installation."
        }
    }

    $staged = Join-Path $project ".ship-install.$id"
    $receipt = Join-Path $state ".installed.$id"
    [IO.File]::Copy($binary, $staged)
    [IO.File]::WriteAllText($receipt, $requested.ToLowerInvariant() + "`n")
    Move-InstalledFile $staged $target
    Move-InstalledFile $receipt $installed
    Write-Output "Installed $target"
    Write-Output "Run .\ship.exe init from $project to configure the stack."
} finally {
    if ($staged) { [IO.File]::Delete($staged) }
    if ($receipt) { [IO.File]::Delete($receipt) }
    if ($lockHandle) {
        $lockHandle.Dispose()
        [IO.File]::Delete($lock)
    }
    Remove-Item -LiteralPath $work -Recurse -Force
}
