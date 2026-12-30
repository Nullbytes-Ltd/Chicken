# Optional extension to a stopped, owner-managed Chicken SDK. Only the
# project's private PATH includes the launchers. Never run the supplied tool.
param(
    [Parameter(Mandatory)][ValidatePattern('^[a-zA-Z0-9][a-zA-Z0-9_+-]{0,62}\z')][string]$Name,
    [Parameter(Mandatory)][string]$Path,
    [Parameter(Mandatory)][ValidatePattern('^[a-fA-F0-9]{64}\z')][string]$Sha256,
    [ValidateCount(1,32)][string[]]$StreamOption,
    [switch]$DirectNul,
    [switch]$NativeNul,
    [switch]$RemoteFilter,
    [switch]$LargeIO,
    [ValidateCount(1,32)][string[]]$FilterArgument,
    [ValidatePattern('^[a-zA-Z_][a-zA-Z0-9_]{0,62}\z')][string]$StreamEnvironment
)
$ErrorActionPreference='Stop'
$sdk=Join-Path $env:APPDATA 'chicken\toolchains\native'
$launcher=Join-Path $sdk 'shell\cmd.exe'
if (!(Test-Path -LiteralPath $launcher -PathType Leaf)) { throw 'Install the Windows SDK first' }
if ($RemoteFilter -and (!$NativeNul -or $Name -cnotmatch '^[a-z0-9][a-z0-9_+-]{0,62}\z')) {
    throw 'RemoteFilter requires -NativeNul and a lowercase alias'
}
if ($RemoteFilter -and (!(Test-Path -LiteralPath "$sdk\shell\features.txt" -PathType Leaf) -or
    (Get-Content -LiteralPath "$sdk\shell\features.txt") -cnotcontains 'nul-filter-v1')) {
    throw 'Upgrade the Windows SDK for signed NUL filters'
}
$v2=$LargeIO -or $PSBoundParameters.ContainsKey('FilterArgument')
$numbered=$false
if ($v2) {
    if (!$RemoteFilter) {throw 'FilterArgument and LargeIO require -RemoteFilter'}
    if ((Get-Content -LiteralPath "$sdk\shell\features.txt") -cnotcontains 'nul-filter-v2') {
        throw 'Upgrade the Windows SDK for filter arguments and larger files'
    }
    # One literal per token. Only whole-token file placeholders vary.
    $seen=@{}
    foreach ($argToken in $FilterArgument) {
        if ($argToken -cmatch '^\{(input|output):[1-8]\}\z') {
            $numbered=$true
            if ($seen[$argToken]) {throw 'Duplicate filter file placeholder'}
            $seen[$argToken]=$true
        } elseif ($argToken -cin @('{input}','{output}')) {
            if ($seen[$argToken]) {throw 'Duplicate filter file placeholder'}
            $seen[$argToken]=$true
        } elseif ($argToken -cnotmatch '^(?:--?|/)?[a-zA-Z0-9][a-zA-Z0-9_.+-]{0,62}(?:[=:][a-zA-Z0-9][a-zA-Z0-9_.+-]{0,62})?\z') {
            throw 'Invalid filter argument. Use fixed option tokens, {input} or {output}.'
        }
    }
    if ($numbered) {
        if ((Get-Content -LiteralPath "$sdk\shell\features.txt") -cnotcontains 'nul-filter-v3') {
            throw 'Upgrade the Windows SDK for multiple filter files'
        }
        foreach ($role in 'input','output') {
            if ($seen["{$role}"] -or !$seen["{${role}:1}"]) {
                throw 'Number both input and output placeholders starting at 1'
            }
            for ($index=2; $index -le 8; $index++) {
                if ($seen["{${role}:$index}"] -and !$seen["{${role}:$($index-1)}"]) {
                    throw 'Number filter file placeholders without gaps'
                }
            }
        }
    }
}
if (!$DirectNul -and !$StreamOption -and !$NativeNul -and !$StreamEnvironment) {
    throw 'Specify -NativeNul, -StreamEnvironment, -StreamOption or -DirectNul'
}
if ($NativeNul -and ($DirectNul -or $StreamEnvironment -or $StreamOption)) {
    throw '-NativeNul runs the original program without stream substitutions'
}
if ($StreamEnvironment -and ($DirectNul -or $StreamEnvironment -match '^(CHICKEN_|CARGO_|RUST|COMSPEC$|SYSTEMROOT$|WINDIR$|PATH$|PATHEXT$|TMP$|TEMP$|HOME$|USERPROFILE$|APPDATA$|LOCALAPPDATA$)')) {
    throw 'Use an application-specific stream variable on an unmodified tool'
}
if (($NativeNul -or $StreamEnvironment) -and !(Test-Path -LiteralPath "$sdk\shell\chicken-prepare-batch.exe" -PathType Leaf)) {
    throw 'Upgrade the Windows SDK for native tool support'
}
if ($DirectNul -and !(Test-Path -LiteralPath "$sdk\shell\ck-stdio.dll" -PathType Leaf)) {throw 'Upgrade the Windows SDK for direct NUL support'}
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
if ($DirectNul -and $file.Length -gt 256MB) { throw 'Direct NUL tools must fit in 256 MiB' }
$source=[IO.File]::OpenRead($file.FullName)
try {
    if ((Get-FileHash -InputStream $source -Algorithm SHA256).Hash -ne $Sha256) { throw 'Tool checksum mismatch' }
    $source.Position=0
    # Signing trust is checked at installation. The agent and offline job
    # independently rehash the exact approved bytes before use.
    if ($RemoteFilter) {
        if ((Get-AuthenticodeSignature -LiteralPath $file.FullName).Status -ne 'Valid') {
            throw 'RemoteFilter requires a valid Windows signature'
        }
        if ($file.VersionInfo.OriginalFilename -match '^(cmd|powershell|pwsh|cscript|wscript|mshta|rundll32|regsvr32|msbuild|cmake|ninja|cargo|link|lld|lld-link|ld|rustc|clang|clang\+\+|python[0-9]*|node|bash|sh)(\.exe)?(\.mui)?$') {
            throw 'Only standalone data filters can be registered for remote execution'
        }
    }
    # Inherit the SDK's read/execute ACL. Refuse existing installations.
    if ($DirectNul) {
        # Also exclude catalog-signed files, which can lack an embedded certificate.
        if ((Get-AuthenticodeSignature -LiteralPath $file.FullName).Status -ne 'NotSigned') {
            throw 'DirectNul only supports unsigned tools. Use -NativeNul or a documented stream setting.'
        }
        go run ./windows/toolstdio $Name $Sha256 $file.FullName
        if ($LASTEXITCODE) {throw 'Cannot package this tool for direct NUL access'}
        [IO.File]::Copy("$sdk\shell\ck-stdio.dll",(Join-Path $dir 'ck-stdio.dll'),$false)
        $target='original.bin'
    } else {
        New-Item -ItemType Directory -Path $dir | Out-Null
        $target=$exe
    }
    $dest=[IO.File]::Open((Join-Path $dir $target),[IO.FileMode]::CreateNew,[IO.FileAccess]::Write)
    try { $source.CopyTo($dest) } finally { $dest.Dispose() }
    [IO.File]::WriteAllLines((Join-Path $dir 'paths.txt'),[string[]]@($StreamOption),[Text.Encoding]::ASCII)
    if ($NativeNul -or $StreamEnvironment) {
        $mode=if ($NativeNul) {'native'} else {"env=$StreamEnvironment"}
        [IO.File]::WriteAllText((Join-Path $dir 'stream.txt'),$mode,[Text.Encoding]::ASCII)
    }
    if ($RemoteFilter) {
        $pin=$Sha256.ToLowerInvariant()
        if ($v2) {
            $pin=if ($numbered) {"v3:$pin"} else {"v2:$pin"}
            [IO.File]::WriteAllText((Join-Path $dir 'filter.args'),($FilterArgument -join [char]10),[Text.Encoding]::ASCII)
        }
        [IO.File]::WriteAllText((Join-Path $dir 'filter.sha256'),$pin,[Text.Encoding]::ASCII)
    }
    [IO.File]::Copy($launcher,(Join-Path $tools $exe),$false)
} finally {
    $source.Dispose()
}
