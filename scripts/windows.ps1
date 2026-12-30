# Run from the checkout as the unprivileged user who will run Chicken.
# This installs only the pinned native x64 toolchain into a new SDK folder.
param([string]$CacheDirectory = (Join-Path $env:LOCALAPPDATA 'Chicken\archives'))
$ErrorActionPreference='Stop'
if ($env:PROCESSOR_ARCHITECTURE -ne 'AMD64') {throw 'The packaged Windows SDK requires x64'}
$sdk=Join-Path $env:APPDATA 'chicken\toolchains\native'
$cache=$CacheDirectory
if (Test-Path -LiteralPath $sdk) {throw "Refusing to overwrite an existing SDK at $sdk. Move it aside before installing."}
New-Item -ItemType Directory -Path $cache -Force | Out-Null
New-Item -ItemType Directory -Path $sdk | Out-Null
go build -trimpath -buildvcs=false -o bin\chicken.exe ./cmd/chicken
if ($LASTEXITCODE) {throw 'CLI build failed'}
$ProgressPreference='SilentlyContinue'
function Get-ChickenArchive($url,$hash,$destination,$strip=0) {
  $archive=Join-Path $cache ($url.Split('/')[-1])
  if (!(Test-Path -LiteralPath $archive)) {
    Invoke-WebRequest -UseBasicParsing -Uri $url -OutFile $archive
  }
  if ((Get-FileHash -LiteralPath $archive).Hash -ne $hash) { throw "Checksum mismatch for $archive" }
  tar.exe -xf $archive -C $destination "--strip-components=$strip"
  if ($LASTEXITCODE) {throw "Cannot unpack $archive"}
}
Get-ChickenArchive 'https://github.com/mstorsjo/llvm-mingw/releases/download/20261215/llvm-mingw-20261215-ucrt-x86_64.zip' '3a8a99a53ba23f48e8f9c41214e3170a97aeb1b0b7d9dd2eb4e2c514669a2797' $sdk 1
foreach ($driver in 'clang','clang++') {
  Copy-Item -LiteralPath "$sdk\bin\clang-23.exe" -Destination "$sdk\bin\$driver.exe" -Force
}
Get-ChickenArchive 'https://github.com/Kitware/CMake/releases/download/v3.31.10/cmake-3.31.10-windows-x86_64.zip' '13d1a463d7130df5339baedd63d8ae990aaf385062b2f42f372796143ae94086' $sdk 1
$rust=@{
  'rustc'='c6014908d7ac053a3255c2dc84b2e5ca610f025e2e2fde61ee355d207847a790'
  'rust-std'='5ea6ae34ad54afa4a0c1a754777b1158672b4dba4e6f903f50c8e4d4616b306d'
  'rust-mingw'='e7c3d3faa0fe5a80b1b8014e9b27ec1a91af83793c10e0320833164939bd989a'
  'cargo'='df31a4240697a3b3adb281080b880a2077d35de599e3f8810130a07efcae01e3'
}
foreach($tool in $rust.Keys) {
  Get-ChickenArchive "https://static.rust-lang.org/dist/2026-12-24/$tool-1.101.0-x86_64-pc-windows-gnu.tar.xz" $rust[$tool] $sdk 2
}
# Package private child streams only for the pinned SDK tools. No system
# DLLs, device definitions, access policies or installed applications change.
$bin=Join-Path $sdk 'bin'
$buildDir=(New-Item -ItemType Directory -Path (Join-Path $cache ("build-"+[guid]::NewGuid().ToString('N')))).FullName
go run ./windows/cargo $bin $buildDir
if ($LASTEXITCODE) {throw 'Cannot package Windows Cargo'}
& "$bin\clang.exe" -O2 -shared '-Wl,--no-insert-timestamp' -o "$bin\chick-io.dll" windows/stdio.c "$buildDir\cargo.def"
if ($LASTEXITCODE) {throw 'Cannot build Cargo child stdio'}
& "$bin\llvm-dlltool.exe" -m i386:x86-64 -d windows/build-script.def -l "$bin\build-script.a"
if ($LASTEXITCODE) {throw 'Cannot build Cargo script import library'}

# The MinGW Makefiles generator uses cmake_link_script, which requires
# NUL even when CMake inherits stdin. Use Ninja with explicit EOF instead.
Get-ChickenArchive 'https://github.com/ninja-build/ninja/archive/refs/tags/v1.13.2.tar.gz' '974d6b2f4eeefa25625d34da3cb36bdcebe7fbce40f4c16ac0835fd1c0cbae17' $buildDir
$src=Join-Path $buildDir 'ninja-1.13.2'
$path="$src\src\subprocess-win32.cc"
$source=[IO.File]::ReadAllText($path)
# Windows scopes LOCAL pipes to the current AppContainer.
if (!$source.Contains('\\pipe\\ninja_pid')) {throw 'Unexpected Ninja pipe source'}
$source=$source.Replace('\\pipe\\ninja_pid','\\pipe\\LOCAL\\ninja_pid')
$start=$source.IndexOf('  SECURITY_ATTRIBUTES security_attributes;')
$end=$source.IndexOf('  STARTUPINFOA startup_info;')
if ($start -lt 0 -or $end -lt $start) {throw 'Unexpected Ninja subprocess source'}
$inputPipe=@'
  // Chicken: give each child a private EOF pipe inside its Windows job.
  HANDLE nul, writer;
  if (!CreatePipe(&nul, &writer, NULL, 0))
    Win32Fatal("CreatePipe");
  CloseHandle(writer);
  if (!SetHandleInformation(nul, HANDLE_FLAG_INHERIT, HANDLE_FLAG_INHERIT))
    Win32Fatal("SetHandleInformation");

'@
[IO.File]::WriteAllText($path, $source.Substring(0,$start)+$inputPipe+$source.Substring($end))
# Keep the SDK fingerprint independent of the cache path and install time.
$options=@(
  "-DCMAKE_CXX_COMPILER=$bin\clang++.exe"
  "-DCMAKE_MAKE_PROGRAM=$bin\mingw32-make.exe"
  '-DCMAKE_EXE_LINKER_FLAGS=-static -Wl,--no-insert-timestamp -s'
  "-DCMAKE_CXX_FLAGS=-O1 -DNDEBUG `"-ffile-prefix-map=$($src.Replace('\','/'))=.`""
  '-DBUILD_TESTING=OFF'
)
& "$bin\cmake.exe" -S $src -B "$src\out" -G 'MinGW Makefiles' @options
if ($LASTEXITCODE) {throw 'Ninja setup failed'}
& "$bin\cmake.exe" --build "$src\out" --target ninja --parallel 2
if ($LASTEXITCODE) {throw 'Ninja build failed'}
Copy-Item -LiteralPath "$src\out\ninja.exe" -Destination $bin -Force
& "$bin\ninja.exe" --version
if ($LASTEXITCODE) {throw 'Ninja is unavailable'}
Copy-Item -LiteralPath "$src\COPYING" -Destination "$sdk\Ninja-LICENSE"
foreach($helper in 'worker','launcher') {
  go build -trimpath -buildvcs=false -o "$sdk\bin\$helper.exe" "./cmd/$helper"
  if ($LASTEXITCODE) {throw "Build failed for $helper"}
}
foreach ($aliasName in 'chicken-rust-link','chicken-clang','chicken-clang++') {
  Copy-Item -LiteralPath "$sdk\bin\launcher.exe" -Destination "$sdk\bin\$aliasName.exe"
}
# Only project jobs select this directory in their private PATH and ComSpec.
go build -trimpath -buildvcs=false -o "$sdk\shell\cmd.exe" ./cmd/shell
if ($LASTEXITCODE) {throw 'Build failed for project shell'}
Copy-Item -LiteralPath "$sdk\shell\cmd.exe" -Destination "$sdk\shell\chicken-prepare-batch.exe"
# The tool installer must never copy a pre-filter launcher for a remote alias.
[IO.File]::WriteAllLines("$sdk\shell\features.txt",[string[]]@('nul-filter-v1','nul-filter-v2','nul-filter-v3'),[Text.Encoding]::ASCII)
# Build the fixed file I/O provider from trusted SDK inputs only. No
# project or registered executable can supply linker options or exports.
$symbols=& "$bin\llvm-nm.exe" --defined-only -j "$sdk\x86_64-w64-mingw32\lib\libkernel32.a"
if ($LASTEXITCODE) {throw 'Cannot read the pinned Win32 import library'}
$exports=@($symbols | ForEach-Object {
  if ($_ -cmatch '^__imp_([a-zA-Z0-9_]+)$') { $Matches[1] }
})
if ($exports -cnotcontains 'CreateFileA' -or $exports -cnotcontains 'CreateFileW') {throw 'Unexpected Win32 imports'}
$def=@('LIBRARY ck-stdio.dll','EXPORTS','CreateFileA=chicken_open_a','CreateFileW=chicken_open')
$def+=@($exports | Where-Object { $_ -cnotin @('CreateFileA','CreateFileW') } | ForEach-Object { "$_=KERNEL32.$_" })
[IO.File]::WriteAllLines("$sdk\shell\stdio-exports.txt",[string[]]$exports,[Text.Encoding]::ASCII)
[IO.File]::WriteAllLines("$buildDir\tool.def",[string[]]$def,[Text.Encoding]::ASCII)
& "$bin\clang.exe" -O2 -shared -DCHICKEN_PROJECT_TOOL '-Wl,--no-insert-timestamp' -o "$sdk\shell\ck-stdio.dll" windows/stdio.c "$buildDir\tool.def" -ladvapi32
if ($LASTEXITCODE) {throw 'Cannot build native project tool stdio'}
# TYPE and COPY require a regular, read-only empty input.
[IO.File]::WriteAllBytes("$sdk\shell\empty",[byte[]]@())
Copy-Item -LiteralPath sandbox\provider.cmake -Destination $sdk
icacls.exe $sdk /grant '*S-1-15-2-2:(OI)(CI)(RX)' /T /Q
if($LASTEXITCODE){throw 'Cannot grant read-only LPAC access'}
