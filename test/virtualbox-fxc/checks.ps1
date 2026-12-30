# Local negative checks. Do not start a VM, agent or elevated process.
$ErrorActionPreference = 'Stop'
Set-StrictMode -Version Latest
. "$PSScriptRoot\common.ps1"
. "$PSScriptRoot\worker.ps1"

function Assert-Rejection([scriptblock]$check) {
    try { & $check } catch { return }
    throw "Accepted unsafe input $check"
}
Confirm-Headroom '60 75 3300' 60 120 70
Confirm-Headroom '8 80 2048' 8 25 80
foreach ($sample in '59 90 3000','121 78 4500','60 69 4400','60 75 2047','60 101 4500','60 90 7000','60 90') {
    Assert-Rejection { Confirm-Headroom $sample 60 120 70 }
}
Assert-Rejection { Confirm-Headroom '7 80 3500' 8 25 80 }
Assert-Rejection { Confirm-Headroom '8 79 3500' 8 25 80 }
Assert-Rejection { Confirm-Headroom '60 80 3500' 8 25 80 }
$policy = [ordered]@{
    mode='strict'; slots=1; cpu_millis=500; memory_mib=768
    timeout_seconds=45; credits=10000; allow_busy=$false
}
Assert-Policy $policy
foreach ($key in $policy.Keys) {
    $changed = $policy + @{}
    $changed[$key] = if ($key -eq 'mode') { 'trusted' } elseif ($key -eq 'allow_busy') { $true } else { 99999 }
    Assert-Rejection { Assert-Policy $changed }
}

$lab = @{
    workerIPv4='10.44.0.10'; guestIPv4='10.44.0.11'
    guestMac='020000000001'; guestUser='Example'
}
Assert-LabPins $lab
$peer = 'https://10.44.0.10:7443'
$lines = @(
    "    fxc_pair_windows_test.go:38: filter signed-fxc on $peer | 4 credits",
    '        local  cmake project  140 credits',
    '--- PASS: TestWindowsSignedFXCTwoHosts (34.10s)',
    'PASS'
)
if ((Read-Evidence $lines 140 $peer) -cne '4 140 34.10') { throw 'Valid output rejected' }
Assert-Rejection { Read-Evidence $lines 141 $peer }
Assert-Rejection { Read-Evidence $lines 140 'https://10.44.0.12:7443' }
Assert-Rejection { Read-Evidence ($lines -replace '--- PASS','--- SKIP') 140 $peer }
Assert-Rejection { Read-Evidence (@($lines[0]) + $lines) 140 $peer }
Assert-Rejection { Read-Evidence $lines[1..3] 140 $peer }
Assert-Rejection { Read-Evidence $lines[0..2] 140 $peer }
Assert-Rejection { Read-Evidence ($lines -replace 'local  cmake project','remote  cmake project') 140 $peer }
Assert-Rejection { Read-Evidence ($lines -replace '4 credits','0 credits') 140 $peer }

# Capture exactly what would go to UAC, without invoking it.
function Start-Process($FilePath,$Verb,$WindowStyle,[switch]$PassThru,$WorkingDirectory,$ArgumentList) {
    if ($Verb -ne 'RunAs' -or $ArgumentList[2] -ne '-Command') { throw 'Unexpected helper format' }
    $ArgumentList[3].Trim('"')
}
$proc = Get-Process -Id $PID
$run = [guid]::NewGuid()
$adapter = [guid]::NewGuid()
Assert-Rejection { Start-FirewallLease $proc $run $adapter ("a"*64 + "'") $lab }
foreach ($invalid in '*','0.0.0.0','127.0.0.1','10.1','203.0.113.1','10.1.1.1/24',"10.0.0.1'",'::1',$lab.workerIPv4) {
    $changed = $lab.Clone()
    $changed.guestIPv4 = $invalid
    Assert-Rejection { Start-FirewallLease $proc $run $adapter ('a'*64) $changed 6>$null }
}
$changed = $lab.Clone()
$changed.guestMac = '*'
Assert-Rejection { Assert-LabPins $changed }
$body = Start-FirewallLease $proc $run $adapter ('a'*64) $lab 6>$null
$null = [scriptblock]::Create($body)
foreach ($s in "Chicken-Strict-FXC-$($run.ToString('N'))", $adapter.ToString(), '-Program $proc.Path',
    "-Protocol TCP -LocalPort 7443 -LocalAddress '10.44.0.10' -RemoteAddress '10.44.0.11'",
    '-InterfaceAlias $dev.Name', 'WaitForExit(900000)', 'finally {', 'Remove-NetFirewallRule -Name $rule') {
    if (!$body.Contains($s)) { throw "Missing $s" }
}
Write-Host 'Policy, evidence and firewall template checks passed.'
