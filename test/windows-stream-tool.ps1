# Run against a fresh disposable SDK, never a production installation.
$ErrorActionPreference='Stop'
$sdk=$env:CHICKEN_TEST_SDK
if (!$sdk -or $sdk -ne (Join-Path $env:APPDATA 'chicken\toolchains\native')) {
    throw 'Set CHICKEN_TEST_SDK to the disposable SDK first'
}
$file=Join-Path $env:APPDATA 'stream-fixture.exe'
& "$sdk\bin\clang.exe" -O2 -o $file test/windows-stream-tool.c
if ($LASTEXITCODE) {throw 'Cannot build stream fixture'}
$pin=(Get-FileHash -LiteralPath $file).Hash
try {
    ./scripts/windows-tool.ps1 -Name unsigned-filter -Path $file -Sha256 $pin -NativeNul -RemoteFilter
    throw 'Accepted unsigned remote filter'
} catch {
    if ($_.Exception.Message -ne 'RemoteFilter requires a valid Windows signature') {throw}
}
$shell="$env:SystemRoot\System32\cmd.exe"
try {
    ./scripts/windows-tool.ps1 -Name bad-filter -Path $shell -Sha256 (Get-FileHash -LiteralPath $shell).Hash -NativeNul -RemoteFilter
    throw 'Accepted a command interpreter as a remote filter'
} catch {
    if ($_.Exception.Message -ne 'Only standalone data filters can be registered for remote execution') {throw}
}
# Signed OS utility with a deterministic, argument-free stdin/stdout interface.
$sort="$env:SystemRoot\System32\sort.exe"
$sortPin=(Get-FileHash -LiteralPath $sort).Hash
./scripts/windows-tool.ps1 -Name signed-sort -Path $sort -Sha256 $sortPin -NativeNul -RemoteFilter
foreach ($invalid in @('@list','/c & command','--output=..\escape','{unknown}','|')) {
    try {
        ./scripts/windows-tool.ps1 -Name bad-args -Path $sort -Sha256 $sortPin -NativeNul -RemoteFilter -FilterArgument @($invalid)
        throw 'Accepted an unsafe filter template'
    } catch {
        if ($_.Exception.Message -notlike 'Invalid filter argument*') { throw }
    }
}
try {
    ./scripts/windows-tool.ps1 -Name bad-args -Path $sort -Sha256 $sortPin -NativeNul -RemoteFilter -FilterArgument @('{input}','{input}')
    throw 'Accepted duplicate input placeholders'
} catch {
    if ($_.Exception.Message -ne 'Duplicate filter file placeholder') {throw}
}
./scripts/windows-tool.ps1 -Name signed-files -Path $sort -Sha256 $sortPin -NativeNul -RemoteFilter -FilterArgument @('/R','{input}','/O','{output}')
./scripts/windows-tool.ps1 -Name signed-reverse -Path $sort -Sha256 $sortPin -NativeNul -RemoteFilter -FilterArgument @('/R')
./scripts/windows-tool.ps1 -Name signed-large -Path $sort -Sha256 $sortPin -NativeNul -RemoteFilter -LargeIO
foreach ($invalid in @(
    '{input:1} {input:3} {output:1}',
    '{input:1} {output:1} {output:1}',
    '{input} {output:1}',
    '{input:1} {output:9}',
    '{input:1} {output:2}',
    '{input:1}')) {
    try {
        ./scripts/windows-tool.ps1 -Name bad-set -Path $sort -Sha256 $sortPin -NativeNul -RemoteFilter -FilterArgument ($invalid.Split(' '))
        throw 'Accepted an unsafe file layout'
    } catch {
        if ($_.Exception.Message -notmatch '^(Number |Duplicate filter|Invalid filter argument)') {throw}
    }
}
# The signed utility sorts one file. The two-pair fixture exercises the
# initiating launcher with a test relay, never as a real sort invocation.
./scripts/windows-tool.ps1 -Name signed-indexed -Path $sort -Sha256 $sortPin -NativeNul -RemoteFilter -FilterArgument @('/R','{input:1}','/O','{output:1}')
./scripts/windows-tool.ps1 -Name signed-pairs -Path $sort -Sha256 $sortPin -NativeNul -RemoteFilter -FilterArgument @('--pair','{input:2}','{output:1}','{input:1}','{output:2}')
if ((Get-FileHash -LiteralPath "$sdk\tools\programs\signed-sort.exe\signed-sort.exe").Hash -ne $sortPin) {
    throw 'Registered filter changed'
}
$opts=@('-i','--output=')
try {
    ./scripts/windows-tool.ps1 -Name stream-fixture -Path $file -Sha256 ('0'*64) -StreamOption $opts
    throw 'Accepted an invalid tool pin'
} catch {
    if ($_.Exception.Message -ne 'Tool checksum mismatch') {throw}
}
./scripts/windows-tool.ps1 -Name stream-fixture -Path $file -Sha256 $pin -StreamOption $opts
if ((Get-FileHash -LiteralPath "$sdk\tools\programs\stream-fixture.exe\stream-fixture.exe").Hash -ne $pin) {
    throw 'The packaged tool changed'
}
./scripts/windows-tool.ps1 -Name direct-fixture -Path $file -Sha256 $pin -DirectNul
if ((Get-FileHash -LiteralPath "$sdk\tools\programs\direct-fixture.exe\original.bin").Hash -ne $pin -or
    (Get-FileHash -LiteralPath $file).Hash -ne $pin) {throw 'Original tool changed'}
$runtime=Join-Path $env:APPDATA 'runtime-fixture.exe'
& "$sdk\bin\clang.exe" -O2 -o $runtime test/windows-runtime-stream.c
if ($LASTEXITCODE) {throw 'Cannot build runtime stream fixture'}
$runtimePin=(Get-FileHash -LiteralPath $runtime).Hash
./scripts/windows-tool.ps1 -Name runtime-native -Path $runtime -Sha256 $runtimePin -NativeNul
./scripts/windows-tool.ps1 -Name runtime-private -Path $runtime -Sha256 $runtimePin -StreamEnvironment VENDOR_NULL_DEVICE
foreach ($name in 'runtime-native','runtime-private') {
    if ((Get-FileHash -LiteralPath "$sdk\tools\programs\$name.exe\$name.exe").Hash -ne $runtimePin) {throw 'Runtime tool changed'}
}
# The signed CMake from the pinned SDK keeps its embedded signature.
$cmake="$sdk\bin\cmake.exe"
$cmakePin=(Get-FileHash -LiteralPath $cmake).Hash
try {
    ./scripts/windows-tool.ps1 -Name signed-reject -Path $cmake -Sha256 $cmakePin -DirectNul
    throw 'Accepted direct packaging of a signed tool'
} catch {
    if ($_.Exception.Message -notlike 'DirectNul only supports unsigned tools*') {throw}
}
if (Test-Path -LiteralPath "$sdk\tools\programs\signed-reject.exe") {throw 'Partial signed tool registration'}
./scripts/windows-tool.ps1 -Name signed-cmake -Path $cmake -Sha256 $cmakePin -NativeNul
$copy="$sdk\tools\programs\signed-cmake.exe\signed-cmake.exe"
if ((Get-FileHash -LiteralPath $copy).Hash -ne $cmakePin -or
    (Get-AuthenticodeSignature -LiteralPath $copy).Status -ne 'Valid') {throw 'Signed tool failed verification'}
./scripts/windows-tool.ps1 -Name signed-configured -Path $cmake -Sha256 $cmakePin -StreamEnvironment VENDOR_NULL_DEVICE
if ((Get-FileHash -LiteralPath "$sdk\tools\programs\signed-configured.exe\signed-configured.exe").Hash -ne $cmakePin) {throw 'Configured signed tool changed'}
$env:CHICKEN_TEST_STREAM_TOOL='1'
