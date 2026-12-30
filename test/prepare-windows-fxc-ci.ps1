# Run locally from the reviewed checkout. Never run this in Actions.
[CmdletBinding()]
param(
    [Parameter(Mandatory)][ValidateSet('initiator','worker')][string]$Role,
    [Parameter(Mandatory)][string]$Peer,
    [switch]$AllowSignedFXC
)
$ErrorActionPreference='Stop'
if ($env:GITHUB_ACTIONS -or $env:PROCESSOR_ARCHITECTURE -ne 'AMD64') {
    throw 'Stage locally on a Windows x64 test host'
}
if ($Role -ceq 'worker' -and !$AllowSignedFXC) { throw 'Worker owner approval requires -AllowSignedFXC' }
if ($Role -cnotin @('initiator','worker')) { throw 'Use a lowercase role' }
if ($Peer -cnotmatch '^https://([0-9.]+|\[[0-9a-fA-F:]+\]):[0-9]{1,5}\z') {
    throw 'Expected the private HTTPS worker IP and port'
}
$who=[Security.Principal.WindowsPrincipal]::new([Security.Principal.WindowsIdentity]::GetCurrent())
if ($who.IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)) { throw 'Use a non-elevated test account' }
Push-Location -LiteralPath (Split-Path $PSScriptRoot -Parent)
$saved=@{}
try {
    $sha=git rev-parse --verify HEAD
    if ($LASTEXITCODE -or $sha -cnotmatch '^[0-9a-f]{40}\z') { throw 'Expected a reviewed Git revision' }
    $dirty=git status --porcelain --untracked-files=normal
    if ($LASTEXITCODE -or $dirty) { throw 'Use a clean checkout' }
    $base=Join-Path $env:APPDATA 'chicken\fxc-ci'
    if (Test-Path -LiteralPath (Join-Path $base $sha)) { throw 'Refusing to overwrite an approved revision' }
    $root=Join-Path $base ('staging-'+[guid]::NewGuid().ToString('N'))
    # Keep builds outside the runner workspace. There is no toolchain fetch,
    # pool initialization, policy override or key generation in this script.
    foreach ($name in 'GOPROXY','GOTOOLCHAIN','GOWORK','GOFLAGS','CGO_ENABLED','GOMAXPROCS') {
        $saved[$name]=[Environment]::GetEnvironmentVariable($name)
    }
    $env:GOPROXY='off'
    $env:GOTOOLCHAIN='local'
    $env:GOWORK='off'
    $env:GOFLAGS=''
    $env:CGO_ENABLED='0'
    $env:GOMAXPROCS='2'
    $pkg='github.com/Nullbytes-Ltd/Chicken/cmd/chicken'
    $pins="-X $pkg.fxcRevision=$sha -X $pkg.fxcRole=$Role -X $pkg.fxcPeer=$Peer"
    New-Item -ItemType Directory -Path "$root\cmd\chicken","$root\bin","$root\test" | Out-Null
    Copy-Item -LiteralPath 'test\windows-fxc-nul.cmake' -Destination "$root\test"
    go build -mod=readonly -trimpath -buildvcs=false -o "$root\bin\chicken.exe" ./cmd/chicken
    if ($LASTEXITCODE) { throw 'CLI build failed' }
    $caps=& "$root\bin\chicken.exe" capabilities | ConvertFrom-Json
    if ($LASTEXITCODE) { throw 'Failed to probe the installed SDK' }
    $mode=if ($Role -eq 'worker') {'native'} else {'private'}
    if ($caps.mode -ne 'strict' -or $caps.backend -ne 'windows-lpac' -or $caps.windows_nul -ne $mode) {
        throw "This role requires Strict LPAC with $mode NUL"
    }
    go test -c -tags fxc_runner -mod=readonly -trimpath -buildvcs=false -ldflags $pins -o "$root\bin\fxc-pair.test.exe" ./cmd/chicken
    if ($LASTEXITCODE) { throw 'Pair test build failed' }
    $stage=Get-Item -LiteralPath $root -Force
    if ($stage.Parent.FullName -ne $base -or ($stage.Attributes -band [IO.FileAttributes]::ReparsePoint)) {
        throw 'Unexpected staging path'
    }
    Rename-Item -LiteralPath $stage.FullName -NewName $sha
    Write-Host "Staged $Role at $sha with image $($caps.image)"
} finally {
    foreach ($name in $saved.Keys) { [Environment]::SetEnvironmentVariable($name,$saved[$name]) }
    Pop-Location
}
