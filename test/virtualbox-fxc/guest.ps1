#requires -Version 5.1
# Run once from the read-only enrollment disc in a dedicated standard-user shell.
$ErrorActionPreference = 'Stop'
Set-StrictMode -Version Latest
. "$PSScriptRoot\common.ps1"
Assert-User
$root = Join-Path $env:LOCALAPPDATA ChickenPair
$pins = Get-Content -LiteralPath "$PSScriptRoot\pins.json" -Raw | ConvertFrom-Json
Assert-LabPins $pins
if ($env:USERNAME -ne $pins.guestUser -or (Test-Path Env:CHICKEN_FXC_CI_ROLE)) {
    throw 'Expected the enrolled standard profile, outside CI'
}
$peer = 'https://{0}:7443' -f $pins.workerIPv4
$helper = "$PSScriptRoot\fxc-identity.exe"
$test = "$root\bin\fxc-pair.test.exe"
$port = [IO.Ports.SerialPort]::new('COM1', 19200)
$port.ReadTimeout = 1000
$port.WriteTimeout = 5000
$port.NewLine = [string][char]10

function Receive-Line([int]$seconds) {
    $clock = [Diagnostics.Stopwatch]::StartNew()
    $line = [Text.StringBuilder]::new()
    while (!$seconds -or $clock.Elapsed.TotalSeconds -lt $seconds) {
        try { $byte = $port.ReadByte() } catch [TimeoutException] {
            if ($line.Length) { throw 'Partial frame' }
            continue
        }
        if ($byte -eq 10) { return $line.ToString() }
        if ($byte -lt 32 -or $byte -gt 126 -or $line.Length -ge 1200) { throw 'Invalid frame' }
        $null = $line.Append([char]$byte)
    }
    throw 'Control timeout'
}

function Confirm-Link {
    $clock = [Diagnostics.Stopwatch]::StartNew()
    do {
        $up = @([Net.NetworkInformation.NetworkInterface]::GetAllNetworkInterfaces() |
            Where-Object { $_.OperationalStatus -eq 'Up' -and $_.NetworkInterfaceType -ne 'Loopback' })
        if ($up.Count -eq 1 -and $up[0].GetPhysicalAddress().ToString() -eq $pins.guestMac) {
            $ip = $up[0].GetIPProperties()
            if ($ip.GatewayAddresses.Count) { throw 'Guest gateway detected' }
            $v4 = @($ip.UnicastAddresses | Where-Object { $_.Address.AddressFamily -eq 'InterNetwork' })
            if ($v4.Count -eq 1 -and $v4[0].Address.ToString() -eq $pins.guestIPv4) { return }
        }
        Start-Sleep -Seconds 1
    } while ($clock.Elapsed.TotalSeconds -lt 75)
    throw 'No isolated link'
}

function Invoke-Pair([string]$token) {
    $phase = 'preflight'
    $dir = Join-Path $root "fxc-$token"
    $created = $false
    $log = Join-Path $root 'last-fxc.log'
    try {
        Assert-Pin $helper $pins.helper
        Assert-Pin $test $pins.test
        Assert-Pin "$root\test\windows-fxc-nul.cmake" $pins.fixture
        $phase = 'capabilities'
        Assert-Pool "$root\bin\chicken.exe" private $pins
        $before = Get-Spent
        $phase = 'network'
        Confirm-Link
        # Network startup can schedule CPU-intensive work well after DHCP.
        # Wait here, before issuing keys or asking the owner for elevation.
        $phase = 'settling'
        $settled = & $helper settle
        if ($LASTEXITCODE) { throw 'No quiet window after link-up' }
        Confirm-Link
        $phase = 'identity'
        $null = New-Item -ItemType Directory -Path $dir
        $created = $true
        Push-Location -LiteralPath $dir
        try {
            $pub = & $helper guest
            if ($LASTEXITCODE -or $pub -cnotmatch '^[a-f0-9]{64}$') { throw 'Key generation failed' }
        } finally { Pop-Location }
        $now = [DateTimeOffset]::UtcNow.ToUnixTimeSeconds()
        $port.WriteLine("READY $token $pub $now $before $settled")
        foreach ($file in 'ca','initiator') {
            $phase = $file
            $frame = Receive-Line 90
            if ($frame -cnotmatch "^$file $token ([A-Za-z0-9+/]{128,1100}={0,2})$") { throw 'Expected public certificate' }
            [IO.File]::WriteAllBytes("$dir\$file.pem",[Convert]::FromBase64String($Matches[1]))
            $port.WriteLine("ACK $token $file")
        }
        $phase = 'dispatch'
        $request = Receive-Line 300
        if ($request -ceq "CANCEL $token") { return "CANCELLED $token" }
        if ($request -cne "RUN $token") { throw 'Unexpected request' }
        Confirm-Link
        # UAC might have taken a while. Do not rely on the preflight sample.
        $phase = 'pressure'
        $fresh = & $helper idle
        if ($LASTEXITCODE) { throw 'No quiet window immediately before the test' }
        Confirm-Link
        $port.WriteLine("START $token $fresh")
        $phase = 'test'
        $env:CHICKEN_TEST_CLI = '1'
        $env:CHICKEN_TEST_FXC_PEER = $peer
        $env:CHICKEN_TEST_FXC_CA = "$dir\ca.pem"
        $env:CHICKEN_TEST_FXC_CERT = "$dir\initiator.pem"
        $env:CHICKEN_TEST_FXC_KEY = "$dir\initiator.key"
        Push-Location -LiteralPath "$root\cmd\chicken"
        try {
            $lines = @(& $test '-test.timeout=14m' '-test.v' '-test.run' '^TestWindowsSignedFXCTwoHosts$')
            $code = $LASTEXITCODE
            $lines | Set-Content -LiteralPath $log
            if ($code) {
                if ($lines -match 'host is busy or pool is full') { $phase = 'busy' }
                elseif ($lines -match 'deadline exceeded') { $phase = 'deadline' }
                elseif ($lines -match 'credits exhausted|insufficient credits') { $phase = 'credits' }
                elseif ($lines -match 'connection|handshake|dial tcp') { $phase = 'connection' }
                throw "Test exit $code"
            }
        } finally { Pop-Location }
        $phase = 'evidence'
        $after = Get-Spent
        $cost = Read-Evidence $lines ($after - $before) $peer
        return "PASS $token $cost $after"
    } catch {
        Add-Content -LiteralPath $log -Value "$token $phase $_"
        return "FAIL $token $phase"
    } finally {
        if ($created) { Clear-Identity $dir @('initiator.key','ca.pem','initiator.pem') }
    }
}

# The dedicated process and all of its children use only the last virtual CPU.
(Get-Process -Id $PID).ProcessorAffinity = 4
$env:GOMAXPROCS = '1'
$env:GOPROXY = 'off'
$env:GOTOOLCHAIN = 'local'
$port.Open()
try {
    Write-Host 'Chicken FXC ready. Lock this session before saving the VM.'
    while ($true) {
        try { $frame = Receive-Line 0 } catch {
            if (!$port.IsOpen) { throw }
            continue
        }
        if ($frame -cmatch '^HELLO ([0-9a-f]{32})$') {
            $nonce = $Matches[1]
            try { $response = Invoke-Pair $nonce } catch {
                $port.WriteLine("FAIL $nonce cleanup")
                throw
            }
            Write-Host $response
            $port.WriteLine($response)
        } elseif ($frame -cmatch '^PING ([0-9a-f]{32})$') {
            $port.WriteLine("PONG $($Matches[1])")
        }
    }
} finally { $port.Dispose() }
