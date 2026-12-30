# Host only. Pass a validated VM UUID to every VBoxManage operation.
function Invoke-VBox {
    & $vbox @args
    if ($LASTEXITCODE) { throw "VBoxManage $($args[0]) failed ($LASTEXITCODE)" }
}

function Assert-Machine([string]$state) {
    $info = Invoke-VBox showvminfo $id --machinereadable
    $required = @(
        ('VMState="{0}"' -f $state), ('"SATA-ImageUUID-0-0"="{0}"' -f $diskId),
        'cpuexecutioncap=40','cpus=3','memory=6144','vmprocpriority="low"',
        'nic1="hostonly"','hostonlyadapter1="VirtualBox Host-Only Ethernet Adapter"',
        ('macaddress1="{0}"' -f $pins.guestMac),'cableconnected1="off"','vrde="off"',
        'clipboard="disabled"','draganddrop="disabled"','uart1="0x03f8,4"',
        ('uartmode1="client,\\.\pipe\ChickenFXC-{0}"' -f $id)
    )
    foreach ($n in 2..8) { $required += ('nic{0}="none"' -f $n) }
    foreach ($n in 2..4) { $required += ('uart{0}="off"' -f $n) }
    foreach ($item in $required) {
        if ($info -notcontains $item) { throw "Expected $item" }
    }
    $machine = (New-Object -ComObject VirtualBox.VirtualBox).FindMachine($id)
    $xml = Get-Content -LiteralPath $machine.SettingsFilePath -Raw
    if ($info -match '^SharedFolder' -or $xml -match 'discard="true"' -or
        $xml -notmatch 'type="HardDisk".*bandwidthGroup="ChickenDisk"' -or
        !((Invoke-VBox showvminfo $id) -match 'ChickenDisk., Type: Disk, Limit: 16 MiB/s')) {
        throw 'Unexpected shared folder or VM disk policy'
    }
    if ((Get-PSDrive C).Free -lt 20GB) { throw 'Insufficient space to run and save the VM' }
}

function New-ControlPipe {
    if (!('ChickenPipe' -as [type])) {
        Add-Type -TypeDefinition @"
using System.Runtime.InteropServices;
using Microsoft.Win32.SafeHandles;
public static class ChickenPipe {
    [DllImport("kernel32.dll", SetLastError=true)]
    public static extern bool GetNamedPipeClientProcessId(SafePipeHandle handle, out uint pid);
}
"@
    }
    $opts = [IO.Pipes.PipeOptions]::CurrentUserOnly -bor [IO.Pipes.PipeOptions]::Asynchronous
    [IO.Pipes.NamedPipeServerStream]::new("ChickenFXC-$id",'InOut',1,'Byte',$opts,4096,4096)
}

function Connect-Guest([switch]$Interactive) {
    $connection = $pipe.WaitForConnectionAsync()
    $frontend = if ($Interactive) { 'separate' } else { 'headless' }
    Invoke-VBox startvm $id --type $frontend
    if (!$connection.Wait(30000)) { throw 'VM did not connect to its serial port' }
    [uint32]$client = 0
    $machine = (New-Object -ComObject VirtualBox.VirtualBox).FindMachine($id)
    if (![ChickenPipe]::GetNamedPipeClientProcessId($pipe.SafePipeHandle,[ref]$client) -or
        !$client -or $client -ne $machine.SessionPID) {
        throw 'Unexpected VM serial client'
    }
    Write-Host "Private serial channel connected to VM process $client"
}

function Send-Frame([string]$line) {
    $data = [Text.Encoding]::ASCII.GetBytes($line + [char]10)
    # Pace writes for an emulated 16550 UART with a 16-byte FIFO.
    for ($i = 0; $i -lt $data.Length; $i += 8) {
        $size = [Math]::Min(8, $data.Length - $i)
        if (!$pipe.WriteAsync($data,$i,$size).Wait(3000)) { throw 'Serial write timeout' }
        Start-Sleep -Milliseconds 24
    }
}

function Receive-Frame([int]$seconds) {
    $clock = [Diagnostics.Stopwatch]::StartNew()
    $line = [Text.StringBuilder]::new()
    $b = [byte[]]::new(1)
    while ($line.Length -le 200) {
        $ms = [int]($seconds * 1000 - $clock.ElapsedMilliseconds)
        if ($ms -le 0) { throw 'Serial read timeout' }
        $read = $pipe.ReadAsync($b,0,1)
        if (!$read.Wait($ms)) { throw 'Serial response timeout' }
        if (!$read.Result) { throw 'Serial session closed' }
        if ($b[0] -eq 10) { return $line.ToString() }
        if ($b[0] -lt 32 -or $b[0] -gt 126) { throw 'Invalid serial response' }
        $null = $line.Append([char]$b[0])
    }
    throw 'Oversized serial response'
}
