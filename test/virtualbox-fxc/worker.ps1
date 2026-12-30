function Confirm-Headroom([string]$sample, [int]$minSeconds, [int]$maxSeconds, [int]$minIdle) {
    if ($sample -cnotmatch '^([0-9]{1,3}) ([0-9]{2,3}) ([0-9]{1,5})$' -or
        [int]$Matches[1] -lt $minSeconds -or [int]$Matches[1] -gt $maxSeconds -or
        [int]$Matches[2] -lt $minIdle -or [int]$Matches[2] -gt 100 -or
        [int]$Matches[3] -lt 2048 -or [int]$Matches[3] -gt 6144) {
        throw 'Invalid guest headroom evidence'
    }
    Write-Host "Waited $($Matches[1])s. Quiet window minima - $($Matches[2])% idle CPU, $($Matches[3]) MiB available."
}

function Assert-Network {
    $dev = Get-NetAdapter -InterfaceDescription 'VirtualBox Host-Only Ethernet Adapter'
    $ip = Get-NetIPAddress -IPAddress $pins.workerIPv4
    $running = @(Invoke-VBox list runningvms)
    if ($running.Count -ne 1 -or $running[0] -notmatch $id -or
        @($dev).Count -ne 1 -or [guid]$dev.InterfaceGuid -ne $adapterId -or
        @($ip).Count -ne 1 -or $dev.IfIndex -ne $ip.InterfaceIndex -or
        (Get-NetIPInterface -InterfaceIndex $dev.IfIndex | Where-Object Forwarding -ne 'Disabled') -or
        (Get-NetRoute -InterfaceIndex $dev.IfIndex | Where-Object DestinationPrefix -In @('0.0.0.0/0','::/0'))) {
        throw 'Expected a single isolated VM and the approved host-only interface'
    }
    Assert-PortFree
}

function Assert-PortFree {
    if ([Net.NetworkInformation.IPGlobalProperties]::GetIPGlobalProperties().GetActiveTcpListeners().Port -contains 7443) {
        throw 'TCP port 7443 is in use'
    }
}

# The broker must also exit if the controlling PowerShell process disappears.
# Its children still run inside Chicken's own, more restrictive LPAC jobs.
function New-WorkerJob {
    if (!('ChickenLease' -as [type])) {
        Add-Type -TypeDefinition @'
using System;
using System.Runtime.InteropServices;
using Microsoft.Win32.SafeHandles;
public static class ChickenLease {
    [DllImport("kernel32.dll", SetLastError=true)]
    static extern SafeFileHandle CreateJobObject(IntPtr attributes, string name);
    [DllImport("kernel32.dll", SetLastError=true)]
    static extern bool SetInformationJobObject(SafeFileHandle job, int kind, byte[] info, int size);
    [DllImport("kernel32.dll", SetLastError=true)]
    public static extern bool AssignProcessToJobObject(SafeFileHandle job, IntPtr process);
    public static SafeFileHandle Create() {
        var job = CreateJobObject(IntPtr.Zero, null);
        // x64 JOBOBJECT_EXTENDED_LIMIT_INFORMATION, BasicLimitInformation.LimitFlags
        var info = new byte[144];
        BitConverter.GetBytes(0x2000).CopyTo(info, 16); // JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
        if (!job.IsInvalid && SetInformationJobObject(job, 9, info, info.Length)) return job;
        job.Dispose();
        throw new InvalidOperationException("Cannot create worker lease");
    }
}
'@
    }
    [ChickenLease]::Create()
}

function Start-FirewallLease([Diagnostics.Process]$process, [guid]$run, [guid]$adapter, [string]$hash, $network) {
    # Only this fixed operation requests UAC. Use typed numbers, GUIDs,
    # canonical private addresses and a hex digest. Never embed arbitrary text.
    Assert-LabPins $network
    $workerIP = [Net.IPAddress]::Parse($network.workerIPv4).ToString()
    $guestIP = [Net.IPAddress]::Parse($network.guestIPv4).ToString()
    if ($hash -cnotmatch '\A[0-9A-Fa-f]{64}\z') { throw 'Invalid worker pin' }
    $body = @'
$ErrorActionPreference = 'Stop'
$env:PSModulePath = $PSHOME + '\Modules'
$rule = 'Chicken-Strict-FXC-@RUN@'
$proc = Get-Process -Id @PID@
if ($proc.HasExited -or $proc.ProcessName -ne 'chicken' -or
    $proc.StartTime.ToUniversalTime().Ticks -ne @TIME@ -or
    (Get-FileHash -LiteralPath $proc.Path).Hash -ne '@HASH@') { exit 11 }
$dev = Get-NetAdapter -InterfaceDescription 'VirtualBox Host-Only Ethernet Adapter'
if (@($dev).Count -ne 1 -or [guid]$dev.InterfaceGuid -ne [guid]'@ADAPTER@' -or
    [Management.Automation.WildcardPattern]::ContainsWildcardCharacters($dev.Name) -or
    !(Get-NetIPAddress -IPAddress '@WORKER@' -InterfaceIndex $dev.IfIndex)) { exit 12 }
$listener = Get-NetTCPConnection -State Listen -OwningProcess $proc.Id
if (@($listener).Count -ne 1 -or $listener.LocalPort -ne 7443 -or
    $listener.LocalAddress -ne '@WORKER@') { exit 13 }
if (Get-NetFirewallRule -Name $rule -ErrorAction SilentlyContinue) { exit 14 }
try {
    $null = New-NetFirewallRule -Name $rule -DisplayName $rule -Program $proc.Path -Direction Inbound -Action Allow -Protocol TCP -LocalPort 7443 -LocalAddress '@WORKER@' -RemoteAddress '@GUEST@' -InterfaceAlias $dev.Name -EdgeTraversalPolicy Block -Enabled True -Profile Any
    $null = $proc.WaitForExit(900000)
} finally {
    Remove-NetFirewallRule -Name $rule -ErrorAction Stop
}
exit 0
'@
    $body = $body.Replace('@RUN@',$run.ToString('N')).Replace('@ADAPTER@',$adapter.ToString())
    $body = $body.Replace('@WORKER@',$workerIP).Replace('@GUEST@',$guestIP)
    $body = $body.Replace('@PID@',[string]$process.Id).Replace('@HASH@',$hash)
    $body = $body.Replace('@TIME@',[string]$process.StartTime.ToUniversalTime().Ticks)
    $null = [scriptblock]::Create($body)
    $system = [Environment]::SystemDirectory
    Write-Host "Approve UAC for temporary inbound rule Chicken-Strict-FXC-$($run.ToString('N'))"
    Start-Process -FilePath "$system\WindowsPowerShell\v1.0\powershell.exe" -Verb RunAs -WindowStyle Hidden -PassThru -WorkingDirectory $system -ArgumentList @('-NoProfile','-NonInteractive','-Command',('"'+$body+'"'))
}

function Wait-Firewall {
    $clock = [Diagnostics.Stopwatch]::StartNew()
    while ($clock.Elapsed.TotalSeconds -lt 45) {
        if ($agent.HasExited -or $firewall.HasExited) { throw "Worker or firewall setup exited ($($firewall.ExitCode))" }
        $active = Get-NetFirewallRule -PolicyStore ActiveStore -Name $rule -ErrorAction SilentlyContinue
        if ($active -and $active.Enabled -eq 'True' -and $active.Action -eq 'Allow') { return }
        Start-Sleep -Milliseconds 500
    }
    throw 'Timed out waiting for the temporary rule'
}

function Assert-RuleRemoved {
    foreach ($store in 'PersistentStore','ActiveStore') {
        if (Get-NetFirewallRule -PolicyStore $store -ErrorAction Stop | Where-Object Name -eq $rule) {
            throw "Firewall rule still present in $store - $rule"
        }
    }
}
