# Optional extension to a stopped, owner-managed Chicken SDK. Only the
# project's private PATH includes the launchers. Never run the supplied tool.
param(
    [Parameter(Mandatory)][ValidatePattern('^[a-zA-Z0-9][a-zA-Z0-9_+-]{0,62}\z')][string]$Name,
    [Parameter(Mandatory)][string]$Path,
    [Parameter(Mandatory)][ValidatePattern('^[a-fA-F0-9]{64}\z')][string]$Sha256,
    [Parameter(Mandatory)][ValidateCount(1,32)][string[]]$StreamOption
)
$ErrorActionPreference='Stop'
$sdk=Join-Path $env:APPDATA 'chicken\toolchains\native'
$launcher=Join-Path $sdk 'shell\cmd.exe'
if (!(Test-Path -LiteralPath $launcher -PathType Leaf)) { throw 'Install the Windows SDK first' }
foreach ($option in $StreamOption) {
    if ($option -cnotmatch '^(-{1,2}|/)[A-Za-z0-9][A-Za-z0-9_-]{0,62}[=:]?\z') {
        throw "Expected a path option such as -o, --output= or /log: (got $option)"
    }
}
if ($Name -match '^(con|prn|aux|nul|com[0-9]|lpt[0-9])$') { throw 'Reserved device name' }
$exe="$Name.exe"
$tools=Join-Path $sdk 'tools'
$dir=Join-Path $tools "programs\$exe"
foreach ($folder in @("$sdk\bin","$sdk\shell","$env:SystemRoot\System32",$tools)) {
    if (Test-Path -LiteralPath (Join-Path $folder $exe)) { throw "Tool name already in use: $exe" }
}
$file=Get-Item -LiteralPath $Path
if ($file.PSIsContainer -or $file.Extension -ne '.exe') { throw 'Expected a standalone executable' }
$source=[IO.File]::OpenRead($file.FullName)
try {
    if ((Get-FileHash -InputStream $source -Algorithm SHA256).Hash -ne $Sha256) { throw 'Tool checksum mismatch' }
    $source.Position=0
    # Inherit the SDK's read/execute ACL. Refuse existing installations.
    New-Item -ItemType Directory -Path $dir | Out-Null
    $dest=[IO.File]::Open((Join-Path $dir $exe),[IO.FileMode]::CreateNew,[IO.FileAccess]::Write)
    try { $source.CopyTo($dest) } finally { $dest.Dispose() }
    [IO.File]::WriteAllLines((Join-Path $dir 'paths.txt'),$StreamOption,[Text.Encoding]::ASCII)
    [IO.File]::Copy($launcher,(Join-Path $tools $exe),$false)
} finally {
    $source.Dispose()
}
