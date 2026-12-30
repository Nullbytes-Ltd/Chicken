#requires -Version 7.4
[CmdletBinding(DefaultParameterSetName='Run')]
param(
    [Parameter(Mandatory)][string]$Config,
    [Parameter(ParameterSetName='Check')][switch]$Check,
    [Parameter(ParameterSetName='Enroll')][switch]$Enroll
)

$ErrorActionPreference = 'Stop'
Set-StrictMode -Version Latest
if (!$IsWindows -or [IntPtr]::Size -ne 8) { throw 'Use 64-bit PowerShell 7 on Windows' }
. "$PSScriptRoot\common.ps1"
. "$PSScriptRoot\vm.ps1"
. "$PSScriptRoot\worker.ps1"
Assert-User
$settings = Get-Content -LiteralPath $Config -Raw | ConvertFrom-Json
$id = ([guid]$settings.vm).ToString()
$diskId = ([guid]$settings.disk).ToString()
$adapterId = [guid]$settings.adapter
$vbox = "$env:ProgramFiles\Oracle\VirtualBox\VBoxManage.exe"
$pair = $settings.staging
$cli = "$pair\source\bin\chicken.exe"
$helper = "$pair\fxc-identity.exe"
$pins = $settings.pins
Assert-LabPins $pins
$vault = "$env:LOCALAPPDATA\Chicken\VMs\$id"
$run = [guid]::NewGuid()
$token = $run.ToString('N')
$rule = "Chicken-Strict-FXC-$token"
$dir = Join-Path $vault "fxc-$token"

function Assert-Staging {
    if ($pair -notmatch '^[A-Za-z]:\\' -or $vault -notmatch '^[A-Za-z]:\\') { throw 'Local paths required' }
    $acl = Get-Acl -LiteralPath $vault
    $me = [Security.Principal.WindowsIdentity]::GetCurrent().User.Value
    if (!$acl.AreAccessRulesProtected -or
        ((Get-Item -LiteralPath $vault).Attributes -band [IO.FileAttributes]::ReparsePoint)) {
        throw 'Use a private, non-inheriting host directory'
    }
    foreach ($entry in $acl.GetAccessRules($true,$true,[Security.Principal.SecurityIdentifier])) {
        if ($entry.AccessControlType -eq 'Allow' -and $entry.IdentityReference.Value -notin @($me,'S-1-5-18')) {
            throw 'Unexpected account in host key directory'
        }
    }
    $vm = (New-Object -ComObject VirtualBox.VirtualBox).FindMachine($id)
    Assert-Pin $vm.GetMedium('SATA',3,0).Location $settings.discHash
    Assert-Pin $helper $pins.helper
    Assert-Pin $cli $pins.cli
}

function Invoke-HostPool {
    # Never point VirtualBox or the UAC process at the test profile.
    $saved = @{}
    $vars = @{ APPDATA="$pair\worker"; LOCALAPPDATA="$pair\worker\cache"; GOMAXPROCS='2'; GOPROXY='off'; GOTOOLCHAIN='local' }
    foreach ($key in $vars.Keys) { $saved[$key] = [Environment]::GetEnvironmentVariable($key) }
    try {
        foreach ($key in $vars.Keys) { [Environment]::SetEnvironmentVariable($key,$vars[$key]) }
        if ($args[0] -eq 'probe') { Assert-Pool $cli native $pins; return (Get-Spent) }
        if ($args[0] -eq 'ledger') { return (Get-Spent) }
        if ($args[0] -ne 'start') { throw 'Unknown host operation' }
        $arguments = @('agent','-listen',('{0}:7443' -f $pins.workerIPv4),'-allow-nul-filter','signed-fxc',
            '-ca','ca.pem','-cert','worker.pem','-key','worker.key')
        Start-Process -FilePath $cli -WorkingDirectory $dir -WindowStyle Hidden -PassThru -ArgumentList $arguments -RedirectStandardError "$dir\agent.err" -RedirectStandardOutput "$dir\agent.out"
    } finally {
        foreach ($key in $saved.Keys) { [Environment]::SetEnvironmentVariable($key,$saved[$key]) }
    }
}

function Confirm-Reply([string]$expected, [int]$seconds) {
    $message = Receive-Frame $seconds
    if ($message -cne $expected) {
        if ($message -cmatch "^FAIL $token ([a-z]+)$") { throw "Guest failed during $($Matches[1])" }
        throw 'Unexpected guest response'
    }
}

function Stop-GuestSession {
    if ($pending) {
        if (!$dispatched) { Send-Frame "CANCEL $token" }
        # A PONG can only follow the guest's identity cleanup, even after an
        # interrupted RUN. Never resubmit or assume that a lost result passed.
        $end = [guid]::NewGuid().ToString('N')
        Send-Frame "PING $end"
        for ($i=0; $i -lt 5; $i++) {
            if ((Receive-Frame 900) -ceq "PONG $end") { return }
        }
        throw 'Guest identity cleanup unconfirmed'
    }
}

function Save-Offline {
    $info = Invoke-VBox showvminfo $id --machinereadable
    if ($info -contains 'VMState="running"') {
        Invoke-VBox controlvm $id setlinkstate1 off
        $info = Invoke-VBox showvminfo $id --machinereadable
        if ($info -notcontains 'cableconnected1="off"') { throw 'Could not isolate guest' }
        Invoke-VBox controlvm $id savestate
    }
    Assert-Machine saved
    Write-Host 'VM saved with its host-only link disconnected.'
}

$agent = $job = $firewall = $null
$pending = $dispatched = $created = $started = $false
$errors = [Collections.Generic.List[string]]::new()
function Invoke-Cleanup([scriptblock]$action) {
    try { & $action } catch { $errors.Add($_.Exception.Message) }
}

$initial = if ($Enroll) { 'poweroff' } else { 'saved' }
Assert-Machine $initial
Assert-Staging
if (@(Invoke-VBox list runningvms).Count) { throw 'Close other VirtualBox guests first' }
$pipe = New-ControlPipe
try {
    if (!$Enroll) {
        Write-Host "Checking Strict LPAC and persistent credits for run $token"
        $before = Invoke-HostPool probe
        Assert-PortFree
    }
    Assert-Machine $initial
    $started = $true
    Connect-Guest -Interactive:$Enroll
    if ($Enroll) {
        Write-Host 'Sign in with the enrolled standard account. Start guest.ps1 on the enrollment disc, then lock the session.'
        $null = Read-Host 'Press Enter after confirming that the guest is locked'
    }
    Start-Sleep -Seconds 3
    Send-Frame "PING $token"
    Confirm-Reply "PONG $token" 30
    if ($Enroll) { return }
    Assert-Machine running
    Assert-Network
    Invoke-VBox controlvm $id setlinkstate1 on
    Write-Host 'Checking Strict LPAC and private NUL. Measuring guest headroom for 60-120 seconds after link-up.'
    $pending = $true
    Send-Frame "HELLO $token"
    $reply = Receive-Frame 300
    if ($reply -cmatch "^FAIL $token ([a-z]+)$") {
        $pending = $false
        throw "Guest failed during $($Matches[1]). See ChickenPair\last-fxc.log inside the VM."
    }
    if ($reply -cnotmatch "^READY $token ([a-f0-9]{64}) ([0-9]{10}) ([0-9]{1,5}) (.+)$") { throw 'Guest not ready' }
    $public = $Matches[1]
    $timestamp = $Matches[2]
    $guestBefore = [int]$Matches[3]
    Confirm-Headroom $Matches[4] 60 120 70
    Write-Host "Preflight passed. Spent guest $guestBefore/10000, worker $before/10000."
    $null = New-Item -ItemType Directory -Path $dir
    $created = $true
    $previousIP = $env:CHICKEN_FXC_WORKER_IPV4
    Push-Location -LiteralPath $dir
    try {
        $env:CHICKEN_FXC_WORKER_IPV4 = $pins.workerIPv4
        & $helper worker $public $timestamp
        if ($LASTEXITCODE) { throw 'Certificate provisioning failed' }
    } finally {
        $env:CHICKEN_FXC_WORKER_IPV4 = $previousIP
        Pop-Location
    }
    foreach ($file in 'ca','initiator') {
        $base64 = [Convert]::ToBase64String([IO.File]::ReadAllBytes("$dir\$file.pem"))
        Send-Frame "$file $token $base64"
        Confirm-Reply "ACK $token $file" 30
    }
    if ($Check) {
        Send-Frame "CANCEL $token"
        Confirm-Reply "CANCELLED $token" 30
        $pending = $false
    } else {
        Assert-Network
        $job = New-WorkerJob
        $agent = Invoke-HostPool start
        if (![ChickenLease]::AssignProcessToJobObject($job,$agent.Handle)) { throw 'Cannot bind worker to launcher' }
        $clock = [Diagnostics.Stopwatch]::StartNew()
        do {
            if ($agent.HasExited -or $clock.Elapsed.TotalSeconds -gt 45) { throw 'Worker failed to listen' }
            Start-Sleep -Milliseconds 500
            $listener = Get-NetTCPConnection -State Listen -OwningProcess $agent.Id -ErrorAction SilentlyContinue
        } until ($listener)
        if (@($listener).Count -ne 1 -or $listener.LocalAddress -ne $pins.workerIPv4 -or
            $listener.LocalPort -ne 7443 -or $agent.Path -ne $cli) { throw 'Wrong worker listener' }
        $firewall = Start-FirewallLease $agent $run $adapterId $pins.cli $pins
        Wait-Firewall
        Write-Host 'Rechecking guest headroom after UAC.'
        $dispatched = $true
        Send-Frame "RUN $token"
        $reply = Receive-Frame 40
        if ($reply -cmatch "^FAIL $token ([a-z]+)$") {
            $pending = $false
            throw "Guest stopped before the build during $($Matches[1])"
        }
        if ($reply -cnotmatch "^START $token (.+)$") { throw 'Missing fresh guest headroom check' }
        Confirm-Headroom $Matches[1] 8 25 80
        Write-Host 'Running TestWindowsSignedFXCTwoHosts over mutual TLS.'
        $reply = Receive-Frame 855
        if ($reply -cmatch "^FAIL $token ([a-z]+)$") {
            $pending = $false
            throw "Guest failed during $($Matches[1]). See ChickenPair\last-fxc.log inside the VM."
        }
        if ($reply -cnotmatch "^PASS $token ([1-9]\d{0,4}) ([1-9]\d{0,4}) (\d+\.\d+) (\d{1,5})$") {
            throw 'Missing fresh two-machine PASS'
        }
        $pending = $false
        $remote = [int]$Matches[1]
        $local = [int]$Matches[2]
        $duration = $Matches[3]
        $guestAfter = [int]$Matches[4]
        if ($agent.HasExited -or $firewall.HasExited -or $guestAfter - $guestBefore -ne $local) {
            throw 'Unexpected lease expiry or guest ledger mismatch'
        }
    }
} finally {
    Invoke-Cleanup { if ($job) { $job.Dispose() } }
    Invoke-Cleanup {
        if ($agent) {
            if (!$agent.HasExited) { $agent.Kill() }
            if (!$agent.WaitForExit(10000)) { throw 'Worker did not stop' }
            Assert-PortFree
        }
    }
    Invoke-Cleanup { if ($started -and !$Enroll) { Invoke-VBox controlvm $id setlinkstate1 off } }
    Invoke-Cleanup {
        if ($firewall -and (!$firewall.WaitForExit(30000) -or $firewall.ExitCode -ne 0)) {
            throw "Firewall helper exit $($firewall.ExitCode) for $rule"
        }
    }
    Invoke-Cleanup { if ($firewall) { Assert-RuleRemoved; Write-Host "Removed and verified $rule" } }
    Invoke-Cleanup { if ($created) { Clear-Identity $dir @('worker.key','worker.pem','initiator.pem','ca.pem','agent.out','agent.err') } }
    Invoke-Cleanup { Stop-GuestSession }
    Invoke-Cleanup { if ($started) { Save-Offline } }
    $pipe.Dispose()
    if ($errors.Count) { throw "Cleanup failed for $token - $($errors -join ', ')" }
}

$after = Invoke-HostPool ledger
if ($Check) {
    if ($after -ne $before) { throw 'Unexpected worker charge during check' }
    Write-Host "CHECK OK. No build, worker or firewall change. Spent guest $guestBefore, worker $before."
} else {
    if ($after - $before -ne $remote) { throw 'Worker charge mismatch' }
    Write-Host "PASS TestWindowsSignedFXCTwoHosts ($duration seconds) after cleanup."
    Write-Host "Credits charged - local CMake $local ($guestAfter/10000), remote signed FXC $remote ($after/10000)."
}
