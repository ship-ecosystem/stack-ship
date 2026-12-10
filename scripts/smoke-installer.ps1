$ErrorActionPreference = 'Stop'
$installer = Join-Path $PSScriptRoot '../install.ps1'
$scratch = Join-Path ([IO.Path]::GetTempPath()) ('ship-installer-' + [Guid]::NewGuid().ToString('N'))
$archiveName = 'ship-stack_windows_' + (go env GOARCH) + '.tar.gz'
if ($LASTEXITCODE -ne 0) { throw 'Could not determine the Go target architecture.' }
$releaseRoot = Join-Path $scratch 'releases'
$priorRoot = $env:SHIP_STACK_RELEASE_ROOT
[void][IO.Directory]::CreateDirectory($scratch)

function New-TestRelease($Tag, $Assets) {
    [void][IO.Directory]::CreateDirectory($Assets)
    $binary = Join-Path $scratch 'ship.exe'
    & go build -ldflags "-X main.version=$Tag" -o $binary ./cmd/ship-stack
    if ($LASTEXITCODE -ne 0) { throw "Could not build $Tag." }
    $archive = Join-Path $Assets $archiveName
    & tar.exe -czf $archive -C $scratch ship.exe
    if ($LASTEXITCODE -ne 0) { throw "Could not package $Tag." }
    $checksum = (Get-FileHash -LiteralPath $archive).Hash.ToLowerInvariant()
    "$checksum  $archiveName" | Set-Content -LiteralPath (Join-Path $Assets 'SHA256SUMS') -Encoding Ascii
}

function Assert-InstallFailure($Project, $Message) {
    try {
        & $installer -Output $Project -Version v0.0.2 | Out-Null
    } catch {
        if ($_.Exception.Message -notlike "*$Message*") { throw }
        return
    }
    throw "Expected the installer to report '$Message'."
}

try {
    $initial = Join-Path $releaseRoot 'latest/download'
    $updated = Join-Path $releaseRoot 'download/v0.0.2'
    New-TestRelease v0.0.1 $initial
    New-TestRelease v0.0.2 $updated
    $env:SHIP_STACK_RELEASE_ROOT = [Uri]::new($releaseRoot, [UriKind]::Absolute).AbsoluteUri

    Push-Location -LiteralPath $scratch
    try {
        $project = "client's stack"
        & $installer -Output $project
        $ship = Join-Path $scratch "$project/ship.exe"
        if ((& $ship --version) -ne 'ship-stack v0.0.1') { throw 'The installed binary has the wrong version.' }
        if (Test-Path -LiteralPath "$project/ship.json") { throw 'The installer initialized the stack.' }

        & $ship init --no-interaction --service redis
        if ($LASTEXITCODE -ne 0 -or -not (Test-Path -LiteralPath "$project/docker-compose.generated.yml") -or
            (Test-Path -LiteralPath 'ship.json')) { throw 'Init did not use the executable directory.' }
        if (-not (Test-Path -LiteralPath "$project/docker/ship/schema/ship.schema.json") -or
            (Test-Path -LiteralPath "$project/docker/ship-stack")) { throw 'Init did not use the shared Docker asset directory.' }
        $settings = (Get-FileHash -LiteralPath "$project/.env").Hash

        & $installer -Output $project -Version v0.0.2
        if ((& $ship --version) -ne 'ship-stack v0.0.2' -or (Get-FileHash -LiteralPath "$project/.env").Hash -ne $settings) {
            throw 'The upgrade failed to change the binary or preserve the project settings.'
        }

        [void][IO.Directory]::CreateDirectory((Join-Path $scratch 'existing'))
        Set-Content -LiteralPath 'existing/ship.exe' -Value 'User file'
        Assert-InstallFailure 'existing' 'belongs to another installation'
        if ((Get-Content -LiteralPath 'existing/ship.exe') -ne 'User file') { throw 'The user file was overwritten.' }

        Add-Content -LiteralPath (Join-Path $updated $archiveName) -Value 'Corrupt archive'
        Assert-InstallFailure 'corrupt' 'Archive checksum mismatch'
        if (Test-Path -LiteralPath 'corrupt') { throw 'A failed checksum created an installation.' }
    } finally {
        Pop-Location
    }
} finally {
    $env:SHIP_STACK_RELEASE_ROOT = $priorRoot
    Remove-Item -LiteralPath $scratch -Recurse -Force
}
