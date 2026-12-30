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
$env:CHICKEN_TEST_STREAM_TOOL='1'
