# Stage the Windows SDK's standalone x64 shader compiler in a disposable
# test installation. All downloads and trust checks precede agent startup.
param([string]$Package)
$ErrorActionPreference='Stop'
$sdk=$env:CHICKEN_TEST_SDK
if (!$sdk -or $sdk -ne (Join-Path $env:APPDATA 'chicken\toolchains\native') -or
    !(Test-Path -LiteralPath "$sdk\shell\features.txt" -PathType Leaf)) {
    throw 'Set CHICKEN_TEST_SDK to the disposable SDK first'
}
$version='10.0.26100.3916'
$name="microsoft.windows.sdk.cpp.$version.nupkg"
if (!$Package) {
    $Package=Join-Path $env:APPDATA $name
    if (!(Test-Path -LiteralPath $Package)) {
        $ProgressPreference='SilentlyContinue'
        Invoke-WebRequest -UseBasicParsing -Uri "https://api.nuget.org/v3-flatcontainer/microsoft.windows.sdk.cpp/$version/$name" -OutFile $Package
    }
}
$fxc=Join-Path $env:APPDATA 'fxc.exe'
Add-Type -AssemblyName System.IO.Compression.FileSystem
$source=[IO.File]::OpenRead((Get-Item -LiteralPath $Package).FullName)
try {
    if ((Get-FileHash -InputStream $source).Hash -ne '21DFB5DB3397425EE428E0FD54CEDC51AF52DDD10C82433A7CDB483ECBB284AD') {
        throw 'Unexpected Windows SDK package'
    }
    $source.Position=0
    $zip=[IO.Compression.ZipArchive]::new($source)
    try {
        $entry=$zip.GetEntry('c/bin/10.0.26100.0/x64/fxc.exe')
        [IO.Compression.ZipFileExtensions]::ExtractToFile($entry,$fxc,$false)
    } finally { $zip.Dispose() }
} finally { $source.Dispose() }

# The worker only receives the source and private data. Both outputs are
# data files. No shader is loaded or run.
$pin='A5CC32564A657C19244E406A0648F0ED952472EABD3B0CA27B12B9C817F81F64'
$template=@('/nologo','/T','ps_5_0','/E','main','/Fo','{output:1}','/Fc','{output:2}','/setprivate','{input:2}','{input:1}')
./scripts/windows-tool.ps1 -Name signed-fxc -Path $fxc -Sha256 $pin -NativeNul -RemoteFilter -FilterArgument $template
$env:CHICKEN_TEST_FXC='1'
